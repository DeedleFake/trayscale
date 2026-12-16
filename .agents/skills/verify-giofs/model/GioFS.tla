------------------------------ MODULE GioFS ------------------------------
\* Ownership and cancellation machines in internal/giofs:
\*   - Cancellable(ctx): two-reference GCancellable shared by release() and
\*     context.AfterFunc goroutine (stream.go:15-30)
\*   - StreamReader / StreamWriter: GInputStream / GOutputStream ownership &
\*     Close idempotency (stream.go:34-119)
\*   - gioFS.Open / file: regular-file stream vs directory enumerator lifecycle,
\*     init-error cleanup, Read/ReadDir after Close (giofs.go:30-139)
\*   - dirReader: io.Pipe + background goroutine holding its own GFile ref and
\*     AfterFunc(ctx, w.Close) (reader.go:43-70)
\*
\* Each goroutine action and each caller operation is one atomic step, so TLC
\* explores every interleaving of context cancellation, AfterFunc execution,
\* release(), Read/Write, and Close().
EXTENDS Naturals

CONSTANTS
  Part,                        \* "cancellable" | "stream" | "file" | "dir"
  \* Code facts read from internal/giofs/*.go:
  CancellableRefsForAfterFunc, \* stream:19 c.Ref() takes a second ref for AfterFunc
  AfterFuncCancels,            \* stream:22 AfterFunc calls c.Cancel()
  AfterFuncUnrefs,             \* stream:21 AfterFunc defers c.Unref()
  ReleaseCallsStop,            \* stream:25 release() calls stop()
  ReleaseDropsAfterRef,        \* stream:25-27 if stop() returns true, release drops AfterFunc's ref
  ReleaseChecksStop,           \* stream:25-27 release drops AfterFunc's ref ONLY when stop() returns true
  ReaderCloseIdempotent,       \* stream:74-76 StreamReader.Close returns early if r.s == nil
  ReaderCloseClearsStream,     \* stream:80 StreamReader.Close sets r.s = nil
  WriterCloseIdempotent,       \* stream:113-119 StreamWriter.Close checks w.s == nil (FALSE on master!)
  FileInitErrorCloses,         \* giofs:38-40 gioFS.Open calls file.Close() on file.init error
  FileCloseDropsGFile,         \* giofs:130-133 file.Close unrefs file.file and sets nil
  FileCloseIdempotent,         \* giofs:118-139 file.Close checks nil and nils each field
  ClosedFileReturnsInvalid,    \* giofs:87-96 Read/ReadDir return fs.ErrInvalid when closed
  DirReaderRefsFile,           \* reader:47 dirReader calls ref(file) before spawning goroutine
  DirReaderUnrefsFile,         \* reader:49 goroutine defers unref(file)
  DirReaderCancelsPipe         \* reader:54 goroutine registers AfterFunc(ctx, w.Close)

VARIABLES
  \* Shared context
  ctxDone,

  \* Cancellable(ctx) state (used in "cancellable", "stream", "file")
  cActive,      \* BOOLEAN: Cancellable has been created
  cRef,         \* Int: GCancellable reference count
  cCancelled,   \* BOOLEAN: g_cancellable_cancel was called
  afterState,   \* "none" | "registered" | "scheduled" | "done" | "stopped"
  cReleased,    \* BOOLEAN: caller invoked release()

  \* StreamReader / StreamWriter state (Part = "stream")
  isWriter,     \* BOOLEAN: FALSE = StreamReader, TRUE = StreamWriter
  sRef,         \* Int: GInputStream / GOutputStream refcount
  sPtrNil,      \* BOOLEAN: r.s == nil (or w.s == nil)
  sClosedCalls, \* Nat: how many times Close() was called (0..2)

  \* giofs.file state (Part = "file")
  fPc,          \* "unopened" | "open" | "closed"
  fIsDir,       \* BOOLEAN: directory vs regular file
  fFileRef,     \* Int: owned GFile refcount
  fChildRef,    \* Int: owned GInputStream (if !fIsDir) or GFileEnumerator (if fIsDir) refcount
  fStreamNil,   \* BOOLEAN
  fEnumNil,     \* BOOLEAN
  fCloseCalls,  \* Nat: 0..2
  fClosedReadOK,\* ghost: TRUE if Read/ReadDir on closed file did NOT return ErrInvalid

  \* dirReader state (Part = "dir")
  dirCallerRef, \* BOOLEAN: caller still holds its own ref to the directory GFile
  dirFileRef,   \* Int: total GFile refcount (caller + goroutine)
  dirGoPc,      \* "idle" | "running" | "exited"
  pipeReadOpen, \* BOOLEAN: pipe reader r still open
  pipeWriteOpen,\* BOOLEAN: pipe writer w still open
  dirAfterState,\* "none" | "registered" | "scheduled" | "done" | "stopped"

  \* Ghost violation trackers
  useAfterFree, \* TRUE if Cancel/Read/Write/Close/Unref touched an object with ref <= 0
  cancelAfterRel\* TRUE if AfterFunc cancelled c AFTER release() had succeeded before ctxDone

vars == <<
  ctxDone, cActive, cRef, cCancelled, afterState, cReleased,
  isWriter, sRef, sPtrNil, sClosedCalls,
  fPc, fIsDir, fFileRef, fChildRef, fStreamNil, fEnumNil, fCloseCalls, fClosedReadOK,
  dirCallerRef, dirFileRef, dirGoPc, pipeReadOpen, pipeWriteOpen, dirAfterState,
  useAfterFree, cancelAfterRel
>>

Init ==
  /\ ctxDone = FALSE
  /\ cActive = FALSE
  /\ cRef = 0
  /\ cCancelled = FALSE
  /\ afterState = "none"
  /\ cReleased = FALSE
  /\ isWriter \in (IF Part = "stream" THEN BOOLEAN ELSE {FALSE})
  /\ sRef = 0
  /\ sPtrNil = TRUE
  /\ sClosedCalls = 0
  /\ fPc = "unopened"
  /\ fIsDir \in (IF Part = "file" THEN BOOLEAN ELSE {FALSE})
  /\ fFileRef = 0
  /\ fChildRef = 0
  /\ fStreamNil = TRUE
  /\ fEnumNil = TRUE
  /\ fCloseCalls = 0
  /\ fClosedReadOK = FALSE
  /\ dirCallerRef = (Part = "dir")
  /\ dirFileRef = IF Part = "dir" THEN 1 ELSE 0
  /\ dirGoPc = "idle"
  /\ pipeReadOpen = FALSE
  /\ pipeWriteOpen = FALSE
  /\ dirAfterState = "none"
  /\ useAfterFree = FALSE
  /\ cancelAfterRel = FALSE

\* ---------------- Context cancellation ----------------

CancelCtx ==
  /\ ~ctxDone
  /\ ctxDone' = TRUE
  /\ afterState' = IF afterState = "registered" THEN "scheduled" ELSE afterState
  /\ dirAfterState' = IF dirAfterState = "registered" THEN "scheduled" ELSE dirAfterState
  /\ UNCHANGED <<cActive, cRef, cCancelled, cReleased,
                 isWriter, sRef, sPtrNil, sClosedCalls,
                 fPc, fIsDir, fFileRef, fChildRef, fStreamNil, fEnumNil, fCloseCalls, fClosedReadOK,
                 dirCallerRef, dirFileRef, dirGoPc, pipeReadOpen, pipeWriteOpen,
                 useAfterFree, cancelAfterRel>>

\* ---------------- Part 1: Cancellable(ctx) (stream.go:15-30) ----------------

CreateCancellable ==
  /\ Part = "cancellable"
  /\ ~cActive
  /\ cActive' = TRUE
  /\ cRef' = IF CancellableRefsForAfterFunc THEN 2 ELSE 1
  /\ afterState' = IF ctxDone THEN "scheduled" ELSE "registered"
  /\ UNCHANGED <<ctxDone, cCancelled, cReleased,
                 isWriter, sRef, sPtrNil, sClosedCalls,
                 fPc, fIsDir, fFileRef, fChildRef, fStreamNil, fEnumNil, fCloseCalls, fClosedReadOK,
                 dirCallerRef, dirFileRef, dirGoPc, pipeReadOpen, pipeWriteOpen, dirAfterState,
                 useAfterFree, cancelAfterRel>>

\* context.AfterFunc goroutine executes c.Cancel() then defer c.Unref() (stream.go:20-23).
CancellableAfterFunc ==
  /\ afterState = "scheduled"
  /\ useAfterFree' = (useAfterFree \/ cRef <= 0)
  /\ cancelAfterRel' = (cancelAfterRel \/ (cReleased /\ ~ReleaseCallsStop))
  /\ cCancelled' = (cCancelled \/ AfterFuncCancels)
  /\ cRef' = IF AfterFuncUnrefs THEN cRef - 1 ELSE cRef
  /\ afterState' = "done"
  /\ UNCHANGED <<ctxDone, cActive, cReleased,
                 isWriter, sRef, sPtrNil, sClosedCalls,
                 fPc, fIsDir, fFileRef, fChildRef, fStreamNil, fEnumNil, fCloseCalls, fClosedReadOK,
                 dirCallerRef, dirFileRef, dirGoPc, pipeReadOpen, pipeWriteOpen, dirAfterState>>

\* Helper computing release() effect on (cRef, afterState, useAfterFree).
DoRelease(ref, ast) ==
  LET stopped == ReleaseCallsStop /\ ast = "registered"
      dropAfter == IF ReleaseChecksStop
                   THEN (stopped /\ ReleaseDropsAfterRef)
                   ELSE ReleaseDropsAfterRef
      drops == 1 + IF dropAfter THEN 1 ELSE 0
  IN [ref |-> ref - drops,
      ast |-> IF stopped THEN "stopped" ELSE ast,
      uaf |-> (ref < drops)]

ReleaseCancellable ==
  /\ Part = "cancellable"
  /\ cActive
  /\ ~cReleased
  /\ LET r == DoRelease(cRef, afterState) IN
     /\ cRef' = r.ref
     /\ afterState' = r.ast
     /\ useAfterFree' = (useAfterFree \/ r.uaf)
  /\ cReleased' = TRUE
  /\ UNCHANGED <<ctxDone, cActive, cCancelled,
                 isWriter, sRef, sPtrNil, sClosedCalls,
                 fPc, fIsDir, fFileRef, fChildRef, fStreamNil, fEnumNil, fCloseCalls, fClosedReadOK,
                 dirCallerRef, dirFileRef, dirGoPc, pipeReadOpen, pipeWriteOpen, dirAfterState,
                 cancelAfterRel>>

\* ---------------- Part 2: StreamReader & StreamWriter (stream.go:34-119) ----------------

OpenStream ==
  /\ Part = "stream"
  /\ ~cActive
  /\ cActive' = TRUE
  /\ cRef' = IF CancellableRefsForAfterFunc THEN 2 ELSE 1
  /\ afterState' = IF ctxDone THEN "scheduled" ELSE "registered"
  /\ sRef' = 1
  /\ sPtrNil' = FALSE
  /\ UNCHANGED <<ctxDone, cCancelled, cReleased, isWriter, sClosedCalls,
                 fPc, fIsDir, fFileRef, fChildRef, fStreamNil, fEnumNil, fCloseCalls, fClosedReadOK,
                 dirCallerRef, dirFileRef, dirGoPc, pipeReadOpen, pipeWriteOpen, dirAfterState,
                 useAfterFree, cancelAfterRel>>

\* Close() may be called up to twice (e.g. net/http closing body + caller defer Close).
CloseStream ==
  /\ Part = "stream"
  /\ cActive
  /\ sClosedCalls < 2
  /\ sClosedCalls' = sClosedCalls + 1
  /\ LET idemp == IF isWriter THEN WriterCloseIdempotent ELSE ReaderCloseIdempotent
         clears == IF isWriter THEN WriterCloseIdempotent ELSE ReaderCloseClearsStream
     IN
     IF idemp /\ sPtrNil
     THEN UNCHANGED <<cRef, afterState, cReleased, sRef, sPtrNil, useAfterFree>>
     ELSE LET r == DoRelease(cRef, afterState) IN
          /\ useAfterFree' = (useAfterFree \/ sRef <= 0 \/ r.uaf \/ cReleased)
          /\ sRef' = sRef - 1
          /\ sPtrNil' = clears
          /\ cRef' = r.ref
          /\ afterState' = r.ast
          /\ cReleased' = TRUE
  /\ UNCHANGED <<ctxDone, cActive, cCancelled, isWriter,
                 fPc, fIsDir, fFileRef, fChildRef, fStreamNil, fEnumNil, fCloseCalls, fClosedReadOK,
                 dirCallerRef, dirFileRef, dirGoPc, pipeReadOpen, pipeWriteOpen, dirAfterState,
                 cancelAfterRel>>

\* ---------------- Part 3: gioFS.Open & file (giofs.go:30-139) ----------------

\* Open either succeeds (open) or fails inside init() (and calls file.Close() if FileInitErrorCloses).
OpenFile ==
  /\ Part = "file"
  /\ fPc = "unopened"
  /\ \/ \* init succeeds
        /\ fPc' = "open"
        /\ cActive' = TRUE
        /\ cRef' = IF CancellableRefsForAfterFunc THEN 2 ELSE 1
        /\ afterState' = IF ctxDone THEN "scheduled" ELSE "registered"
        /\ fFileRef' = 1
        /\ fChildRef' = 1
        /\ fStreamNil' = fIsDir
        /\ fEnumNil' = ~fIsDir
        /\ UNCHANGED <<cReleased, useAfterFree>>
     \/ \* init fails before creating stream/enumerator (giofs:37-41)
        /\ fPc' = "closed"
        /\ cActive' = TRUE
        /\ IF FileInitErrorCloses
           THEN LET r == DoRelease(IF CancellableRefsForAfterFunc THEN 2 ELSE 1,
                                   IF ctxDone THEN "scheduled" ELSE "registered")
                IN
                /\ cRef' = r.ref
                /\ afterState' = r.ast
                /\ cReleased' = TRUE
                /\ fFileRef' = IF FileCloseDropsGFile THEN 0 ELSE 1
                /\ useAfterFree' = (useAfterFree \/ r.uaf)
           ELSE /\ cRef' = IF CancellableRefsForAfterFunc THEN 2 ELSE 1
                /\ afterState' = IF ctxDone THEN "scheduled" ELSE "registered"
                /\ fFileRef' = 1
                /\ UNCHANGED <<cReleased, useAfterFree>>
        /\ fChildRef' = 0
        /\ fStreamNil' = TRUE
        /\ fEnumNil' = TRUE
  /\ UNCHANGED <<ctxDone, cCancelled, isWriter, sRef, sPtrNil, sClosedCalls,
                 fIsDir, fCloseCalls, fClosedReadOK,
                 dirCallerRef, dirFileRef, dirGoPc, pipeReadOpen, pipeWriteOpen, dirAfterState,
                 cancelAfterRel>>

\* Read (regular file) or ReadDir (directory) on open or closed file (giofs:86-116).
ReadOrReadDirFile ==
  /\ Part = "file"
  /\ fPc \in {"open", "closed"}
  /\ IF fPc = "closed"
     THEN /\ fClosedReadOK' = (fClosedReadOK \/ ~ClosedFileReturnsInvalid)
          /\ UNCHANGED useAfterFree
     ELSE /\ useAfterFree' = (useAfterFree \/ fChildRef <= 0 \/ cRef <= 0)
          /\ UNCHANGED fClosedReadOK
  /\ UNCHANGED <<ctxDone, cActive, cRef, cCancelled, afterState, cReleased,
                 isWriter, sRef, sPtrNil, sClosedCalls,
                 fPc, fIsDir, fFileRef, fChildRef, fStreamNil, fEnumNil, fCloseCalls,
                 dirCallerRef, dirFileRef, dirGoPc, pipeReadOpen, pipeWriteOpen, dirAfterState,
                 cancelAfterRel>>

\* file.Close() called up to twice (giofs:118-139).
CloseFile ==
  /\ Part = "file"
  /\ fPc \in {"open", "closed"}
  /\ fCloseCalls < 2
  /\ fCloseCalls' = fCloseCalls + 1
  /\ fPc' = "closed"
  /\ LET dropChild == (~fStreamNil \/ ~fEnumNil)
         dropGFile == (fFileRef > 0 \/ ~FileCloseIdempotent) /\ FileCloseDropsGFile
         doRel     == (~cReleased \/ ~FileCloseIdempotent)
         r         == IF doRel THEN DoRelease(cRef, afterState)
                      ELSE [ref |-> cRef, ast |-> afterState, uaf |-> FALSE]
     IN
     /\ useAfterFree' = (useAfterFree \/ (dropChild /\ fChildRef <= 0) \/
                         (dropGFile /\ fFileRef <= 0) \/ r.uaf)
     /\ fChildRef' = IF dropChild THEN fChildRef - 1 ELSE fChildRef
     /\ fStreamNil' = IF FileCloseIdempotent THEN TRUE ELSE fStreamNil
     /\ fEnumNil' = IF FileCloseIdempotent THEN TRUE ELSE fEnumNil
     /\ fFileRef' = IF dropGFile THEN fFileRef - 1 ELSE fFileRef
     /\ cRef' = r.ref
     /\ afterState' = r.ast
     /\ cReleased' = (cReleased \/ doRel)
  /\ UNCHANGED <<ctxDone, cActive, cCancelled, isWriter, sRef, sPtrNil, sClosedCalls,
                 fIsDir, fClosedReadOK,
                 dirCallerRef, dirFileRef, dirGoPc, pipeReadOpen, pipeWriteOpen, dirAfterState,
                 cancelAfterRel>>

\* ---------------- Part 4: dirReader goroutine (reader.go:43-70) ----------------

StartDirReader ==
  /\ Part = "dir"
  /\ dirGoPc = "idle"
  /\ dirCallerRef
  /\ dirFileRef' = dirFileRef + (IF DirReaderRefsFile THEN 1 ELSE 0)
  /\ dirGoPc' = "running"
  /\ pipeReadOpen' = TRUE
  /\ pipeWriteOpen' = TRUE
  /\ dirAfterState' = IF DirReaderCancelsPipe
                      THEN (IF ctxDone THEN "scheduled" ELSE "registered")
                      ELSE "none"
  /\ UNCHANGED <<ctxDone, cActive, cRef, cCancelled, afterState, cReleased,
                 isWriter, sRef, sPtrNil, sClosedCalls,
                 fPc, fIsDir, fFileRef, fChildRef, fStreamNil, fEnumNil, fCloseCalls, fClosedReadOK,
                 dirCallerRef, useAfterFree, cancelAfterRel>>

\* Caller drops its own reference to the directory GFile after dirReader returns.
DirCallerDropsRef ==
  /\ Part = "dir"
  /\ dirGoPc # "idle"
  /\ dirCallerRef
  /\ dirCallerRef' = FALSE
  /\ useAfterFree' = (useAfterFree \/ dirFileRef <= 0)
  /\ dirFileRef' = dirFileRef - 1
  /\ UNCHANGED <<ctxDone, cActive, cRef, cCancelled, afterState, cReleased,
                 isWriter, sRef, sPtrNil, sClosedCalls,
                 fPc, fIsDir, fFileRef, fChildRef, fStreamNil, fEnumNil, fCloseCalls, fClosedReadOK,
                 dirGoPc, pipeReadOpen, pipeWriteOpen, dirAfterState, cancelAfterRel>>

\* Caller closes pipe reader r (e.g. consumer stops reading early).
DirCallerClosesPipe ==
  /\ Part = "dir"
  /\ pipeReadOpen
  /\ pipeReadOpen' = FALSE
  /\ UNCHANGED <<ctxDone, cActive, cRef, cCancelled, afterState, cReleased,
                 isWriter, sRef, sPtrNil, sClosedCalls,
                 fPc, fIsDir, fFileRef, fChildRef, fStreamNil, fEnumNil, fCloseCalls, fClosedReadOK,
                 dirCallerRef, dirFileRef, dirGoPc, pipeWriteOpen, dirAfterState,
                 useAfterFree, cancelAfterRel>>

\* context.AfterFunc(ctx, func() { w.Close() }) fires (reader.go:54).
DirAfterFuncRuns ==
  /\ Part = "dir"
  /\ dirAfterState = "scheduled"
  /\ pipeWriteOpen' = FALSE
  /\ dirAfterState' = "done"
  /\ UNCHANGED <<ctxDone, cActive, cRef, cCancelled, afterState, cReleased,
                 isWriter, sRef, sPtrNil, sClosedCalls,
                 fPc, fIsDir, fFileRef, fChildRef, fStreamNil, fEnumNil, fCloseCalls, fClosedReadOK,
                 dirCallerRef, dirFileRef, dirGoPc, pipeReadOpen, useAfterFree, cancelAfterRel>>

\* dirReader goroutine reads file, finishes AddFS (or gets pipe/cancel error), closes writers, defers unref(file).
DirGoroutineExits ==
  /\ Part = "dir"
  /\ dirGoPc = "running"
  /\ useAfterFree' = (useAfterFree \/ dirFileRef <= 0)
  /\ dirGoPc' = "exited"
  /\ pipeWriteOpen' = FALSE
  /\ dirFileRef' = IF DirReaderUnrefsFile THEN dirFileRef - 1 ELSE dirFileRef
  /\ dirAfterState' = IF dirAfterState = "registered" THEN "scheduled" ELSE dirAfterState
  /\ UNCHANGED <<ctxDone, cActive, cRef, cCancelled, afterState, cReleased,
                 isWriter, sRef, sPtrNil, sClosedCalls,
                 fPc, fIsDir, fFileRef, fChildRef, fStreamNil, fEnumNil, fCloseCalls, fClosedReadOK,
                 dirCallerRef, pipeReadOpen, cancelAfterRel>>

Next ==
  \/ CancelCtx
  \/ CreateCancellable
  \/ CancellableAfterFunc
  \/ ReleaseCancellable
  \/ OpenStream
  \/ CloseStream
  \/ OpenFile
  \/ ReadOrReadDirFile
  \/ CloseFile
  \/ StartDirReader
  \/ DirCallerDropsRef
  \/ DirCallerClosesPipe
  \/ DirAfterFuncRuns
  \/ DirGoroutineExits

Spec == Init /\ [][Next]_vars

\* ---------------- Properties ----------------

TypeOK ==
  /\ ctxDone \in BOOLEAN
  /\ afterState \in {"none", "registered", "scheduled", "done", "stopped"}
  /\ fPc \in {"unopened", "open", "closed"}
  /\ dirGoPc \in {"idle", "running", "exited"}

\* 1. No GObject (GCancellable, stream, enumerator, or GFile) is ever touched or
\* unref'd when its refcount is <= 0.
NoUseAfterFree == ~useAfterFree

\* 2. Once all operations, releases, closes, and AfterFunc/goroutines finish,
\* every GObject refcount returns to 0 (no leaks).
NoRefLeak ==
  /\ (Part = "cancellable" /\ cReleased /\ afterState \in {"done", "stopped"}) =>
       cRef = 0
  /\ (Part = "stream" /\ cReleased /\ afterState \in {"done", "stopped"} /\ (~isWriter \/ sClosedCalls = 1)) =>
       (cRef = 0 /\ sRef = 0)
  /\ (Part = "file" /\ fPc = "closed" /\ afterState \in {"done", "stopped", "none"}) =>
       (cRef = 0 /\ fFileRef = 0 /\ fChildRef = 0)
  /\ (Part = "dir" /\ ~dirCallerRef /\ dirGoPc = "exited") =>
       dirFileRef = 0

\* 3. Cancelling ctx while Cancellable is live triggers c.Cancel().
CancelReachesGIO ==
  (Part = "cancellable" /\ cActive /\ ctxDone /\ afterState = "done") => cCancelled

\* 4. Releasing Cancellable before ctx is done stops AfterFunc from cancelling later.
ReleaseStopsCancel == ~cancelAfterRel

\* 5. StreamReader.Close is safe to call twice (no double-unref).
ReaderCloseIdempotentInv ==
  (Part = "stream" /\ ~isWriter) => ~useAfterFree

\* 6. StreamWriter.Close is safe to call twice (expected finding: StreamWriter.Close
\* does not nil w.s, so a second Close double-unrefs w.s and w.c).
WriterCloseIdempotentInv ==
  (Part = "stream" /\ isWriter) => ~useAfterFree

\* 7. Read/ReadDir on a closed giofs.file returns fs.ErrInvalid.
ClosedFileRefuses == ~fClosedReadOK
=============================================================================
