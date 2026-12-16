------------------------------ MODULE OpenFiles ------------------------------
\* GApplication::open file-send workflow: fileArray ref-taking, openFiles
\* waiting off the main thread for Bus.Online (with 30s timeout), showSendFiles
\* and its Select dialog, the pushFile fan-out with work spinner counting, and
\* releasing the opened GFiles after Cancel, timeout, or push completion.
\*
\* Trayscale paths: app = internal/ui/app.go, io = internal/ui/io.go,
\* dlg = internal/ui/dialogs.go, bus = internal/tsutil/bus.go.
\*
\* Models two concurrent GApplication::open batches sharing Bus.Online and
\* App.spinnum, with up to two files per batch and two eligible target peers.
\* Each goroutine step and each GTK main-thread IdleAdd/dialog callback is
\* one atomic step. Code-fact constants are read from the Go source by
\* scripts/check-open-files.
EXTENDS Naturals, Sequences, FiniteSets

CONSTANTS
  MaxOpens,              \* how many GApplication::open invocations to allow (2 = concurrent opens)
  MaxBusFlips,           \* how many times tailscaled goes online/offline
  MaxPushFails,          \* how many pushFile calls fail (Reader or PushFile error)
  \* Code facts read from the Go source:
  FileArrayRefs,         \* app:355-364 fileArray calls Ref() on each GFile
  OpenWaitsOnline,       \* app:447-469 onAppOpen waits on bus.Online off-main-thread before showSendFiles
  GiveUpUnrefsFiles,     \* app:461-466 openFiles calls unrefFiles(files) when online(wait) returns err
  WaitGroupBeforeUnref,  \* app:498-508 showSendFiles waits for wg.Wait() before IdleAdd(unrefFiles)
  PushCallsStopSpin,     \* io:21-23 pushFile pairs a.spin() with defer a.stopSpin()
  CancelPassesNil        \* dlg:168-172 Select dialog calls res(nil) when response != "select"

Opens == 1..MaxOpens
Files == {1, 2}
Peers == {"P1", "P2"}

VARIABLES
  \* Bus online status
  busOnline,
  \* Per-open workflow state
  \* pc: "unused" | "waiting" | "idle_err" | "idle_ok" | "dialog" | "pushing" | "wait_unref" | "done"
  openPc,
  nFiles,         \* 1 or 2 files in this open batch
  fileRefs,       \* [Opens -> [Files -> Int]] GFile reference count (caller drops its ref immediately)
  chosenPeer,     \* [Opens -> {"none"} \cup Peers]
  pushPc,         \* [Opens -> [Files -> "none" | "started" | "reading" | "done"]]
  pushCount,      \* [Opens -> [Files -> [Peers -> Nat]]] ghost: pushes delivered per (open, file, peer)
  \* Shared App main-thread state
  spinnum,        \* App.spinnum (app:56, 90-106)
  mainQ,          \* IdleAdd queue of records
  \* Ghost violation trackers
  useAfterFree,   \* TRUE if pushFile reads a GFile or unrefFiles unrefs a GFile with refcount <= 0
  dialogOffline,  \* TRUE if showSendFiles opened without an online status
  pushOnCancel,   \* TRUE if a push ran after user cancelled Select
  budget

vars == <<
  busOnline, openPc, nFiles, fileRefs, chosenPeer, pushPc, pushCount,
  spinnum, mainQ, useAfterFree, dialogOffline, pushOnCancel, budget
>>

Init ==
  /\ busOnline \in BOOLEAN
  /\ openPc = [o \in Opens |-> "unused"]
  /\ nFiles = [o \in Opens |-> 1]
  /\ fileRefs = [o \in Opens |-> [f \in Files |-> 0]]
  /\ chosenPeer = [o \in Opens |-> "none"]
  /\ pushPc = [o \in Opens |-> [f \in Files |-> "none"]]
  /\ pushCount = [o \in Opens |-> [f \in Files |-> [p \in Peers |-> 0]]]
  /\ spinnum = 0
  /\ mainQ = <<>>
  /\ useAfterFree = FALSE
  /\ dialogOffline = FALSE
  /\ pushOnCancel = FALSE
  /\ budget = [busFlips |-> 0, pushFails |-> 0]

ActiveFiles(o) == IF nFiles[o] = 1 THEN {1} ELSE {1, 2}

\* ---------------- GApplication::open (app:335-337, 355-364, 447-469) ----------------

\* GApplication::open emits with n GFiles; fileArray takes a ref on each (app:360),
\* then GLib drops its own reference when the signal returns.
AppOpens(o) ==
  /\ openPc[o] = "unused"
  /\ \E nf \in {1, 2} :
       /\ nFiles' = [nFiles EXCEPT ![o] = nf]
       /\ fileRefs' = [fileRefs EXCEPT ![o] =
            [f \in Files |-> IF f <= nf THEN (IF FileArrayRefs THEN 1 ELSE 0) ELSE 0]]
       /\ IF OpenWaitsOnline
          THEN /\ openPc' = [openPc EXCEPT ![o] = "waiting"]
               /\ UNCHANGED dialogOffline
          ELSE /\ openPc' = [openPc EXCEPT ![o] = "dialog"]
               /\ dialogOffline' = (dialogOffline \/ ~busOnline)
  /\ UNCHANGED <<busOnline, chosenPeer, pushPc, pushCount, spinnum, mainQ,
                 useAfterFree, pushOnCancel, budget>>

\* ---------------- Bus.Online wait (app:454-469) ----------------

\* Bus changes online state.
BusFlips ==
  /\ budget.busFlips < MaxBusFlips
  /\ busOnline' = ~busOnline
  /\ budget' = [budget EXCEPT !.busFlips = @ + 1]
  /\ UNCHANGED <<openPc, nFiles, fileRefs, chosenPeer, pushPc, pushCount,
                 spinnum, mainQ, useAfterFree, dialogOffline, pushOnCancel>>

\* openFiles' wait on bus.Online returns an online status -> IdleAdd(showSendFiles).
WaitSucceeds(o) ==
  /\ openPc[o] = "waiting"
  /\ busOnline
  /\ openPc' = [openPc EXCEPT ![o] = "idle_ok"]
  /\ mainQ' = Append(mainQ, [kind |-> "open_ok", o |-> o])
  /\ UNCHANGED <<busOnline, nFiles, fileRefs, chosenPeer, pushPc, pushCount,
                 spinnum, useAfterFree, dialogOffline, pushOnCancel, budget>>

\* openFiles' 30s timeout or ctx cancel while offline -> IdleAdd(unrefFiles + notify).
WaitTimesOut(o) ==
  /\ openPc[o] = "waiting"
  /\ ~busOnline
  /\ openPc' = [openPc EXCEPT ![o] = "idle_err"]
  /\ mainQ' = Append(mainQ, [kind |-> "open_err", o |-> o])
  /\ UNCHANGED <<busOnline, nFiles, fileRefs, chosenPeer, pushPc, pushCount,
                 spinnum, useAfterFree, dialogOffline, pushOnCancel, budget>>

\* ---------------- Select dialog responses (app:492-509, dlg:146-185) ----------------

\* User picks a peer and clicks Select.
DialogSelects(o) ==
  /\ openPc[o] = "dialog"
  /\ \E p \in Peers :
       /\ chosenPeer' = [chosenPeer EXCEPT ![o] = p]
       /\ pushPc' = [pushPc EXCEPT ![o] =
            [f \in Files |-> IF f \in ActiveFiles(o) THEN "started" ELSE "none"]]
       /\ IF WaitGroupBeforeUnref
          THEN /\ openPc' = [openPc EXCEPT ![o] = "pushing"]
               /\ UNCHANGED mainQ
          ELSE /\ openPc' = [openPc EXCEPT ![o] = "pushing"]
               /\ mainQ' = Append(mainQ, [kind |-> "unref", o |-> o])
  /\ UNCHANGED <<busOnline, nFiles, fileRefs, pushCount, spinnum,
                 useAfterFree, dialogOffline, pushOnCancel, budget>>

\* User clicks Cancel (or dismisses dialog): options is nil (when CancelPassesNil).
DialogCancels(o) ==
  /\ openPc[o] = "dialog"
  /\ IF CancelPassesNil
     THEN /\ chosenPeer' = [chosenPeer EXCEPT ![o] = "none"]
          /\ openPc' = [openPc EXCEPT ![o] = "wait_unref"]
          /\ mainQ' = Append(mainQ, [kind |-> "unref", o |-> o])
          /\ UNCHANGED <<pushPc, pushOnCancel>>
     ELSE \* Broken cancel that acts as selecting P1
          /\ chosenPeer' = [chosenPeer EXCEPT ![o] = "P1"]
          /\ pushPc' = [pushPc EXCEPT ![o] =
               [f \in Files |-> IF f \in ActiveFiles(o) THEN "started" ELSE "none"]]
          /\ openPc' = [openPc EXCEPT ![o] = "pushing"]
          /\ pushOnCancel' = TRUE
          /\ UNCHANGED mainQ
  /\ UNCHANGED <<busOnline, nFiles, fileRefs, pushCount, spinnum,
                 useAfterFree, dialogOffline, budget>>

\* ---------------- pushFile goroutine steps (io:21-42) ----------------

\* pushFile begins: calls a.spin() (IdleAdd) and starts giofs.Reader(ctx, file).
PushStarts(o, f) ==
  /\ openPc[o] = "pushing"
  /\ pushPc[o][f] = "started"
  /\ useAfterFree' = (useAfterFree \/ fileRefs[o][f] <= 0)
  /\ pushPc' = [pushPc EXCEPT ![o][f] = "reading"]
  /\ mainQ' = Append(mainQ, [kind |-> "spin"])
  /\ UNCHANGED <<busOnline, openPc, nFiles, fileRefs, chosenPeer, pushCount,
                 spinnum, dialogOffline, pushOnCancel, budget>>

\* pushFile finishes (either succeeds or fails on Reader/PushFile) and defers a.stopSpin().
PushFinishes(o, f) ==
  /\ openPc[o] = "pushing"
  /\ pushPc[o][f] = "reading"
  /\ useAfterFree' = (useAfterFree \/ fileRefs[o][f] <= 0)
  /\ pushPc' = [pushPc EXCEPT ![o][f] = "done"]
  /\ mainQ' = IF PushCallsStopSpin THEN Append(mainQ, [kind |-> "stop_spin"]) ELSE mainQ
  /\ \/ \* Push succeeds
        /\ pushCount' = [pushCount EXCEPT ![o][f][chosenPeer[o]] = @ + 1]
        /\ UNCHANGED budget
     \/ \* Push fails (Reader error or tsutil.PushFile error, io:28-39)
        /\ budget.pushFails < MaxPushFails
        /\ budget' = [budget EXCEPT !.pushFails = @ + 1]
        /\ pushCount' = [pushCount EXCEPT ![o][f][chosenPeer[o]] = @ + 1]
  /\ UNCHANGED <<busOnline, openPc, nFiles, fileRefs, chosenPeer, spinnum,
                 dialogOffline, pushOnCancel>>

\* Waiter goroutine: once all wg.Go(pushFile) finish, IdleAdd(unrefFiles) (app:505-508).
WaitGroupFinishes(o) ==
  /\ openPc[o] = "pushing"
  /\ \A f \in ActiveFiles(o) : pushPc[o][f] = "done"
  /\ openPc' = [openPc EXCEPT ![o] = "wait_unref"]
  /\ IF WaitGroupBeforeUnref
     THEN mainQ' = Append(mainQ, [kind |-> "unref", o |-> o])
     ELSE \* Unref was already queued early; move to done directly if already drained
          UNCHANGED mainQ
  /\ UNCHANGED <<busOnline, nFiles, fileRefs, chosenPeer, pushPc, pushCount,
                 spinnum, useAfterFree, dialogOffline, pushOnCancel, budget>>

\* ---------------- Main-thread IdleAdd execution ----------------

MainRunsIdle ==
  /\ mainQ # <<>>
  /\ LET ev == Head(mainQ) IN
     /\ mainQ' = Tail(mainQ)
     /\ CASE ev.kind = "open_ok" ->
             /\ openPc' = [openPc EXCEPT ![ev.o] = "dialog"]
             /\ UNCHANGED <<fileRefs, spinnum, useAfterFree>>
          [] ev.kind = "open_err" ->
             /\ openPc' = [openPc EXCEPT ![ev.o] = "done"]
             /\ IF GiveUpUnrefsFiles
                THEN /\ useAfterFree' = (useAfterFree \/ \E f \in ActiveFiles(ev.o) : fileRefs[ev.o][f] <= 0)
                     /\ fileRefs' = [fileRefs EXCEPT ![ev.o] =
                          [f \in Files |-> IF f \in ActiveFiles(ev.o) THEN fileRefs[ev.o][f] - 1 ELSE fileRefs[ev.o][f]]]
                ELSE UNCHANGED <<fileRefs, useAfterFree>>
             /\ UNCHANGED spinnum
          [] ev.kind = "unref" ->
             /\ useAfterFree' = (useAfterFree \/ \E f \in ActiveFiles(ev.o) : fileRefs[ev.o][f] <= 0)
             /\ fileRefs' = [fileRefs EXCEPT ![ev.o] =
                  [f \in Files |-> IF f \in ActiveFiles(ev.o) THEN fileRefs[ev.o][f] - 1 ELSE fileRefs[ev.o][f]]]
             /\ openPc' = IF openPc[ev.o] = "wait_unref"
                          THEN [openPc EXCEPT ![ev.o] = "done"]
                          ELSE openPc
             /\ UNCHANGED spinnum
          [] ev.kind = "spin" ->
             /\ spinnum' = spinnum + 1
             /\ UNCHANGED <<openPc, fileRefs, useAfterFree>>
          [] ev.kind = "stop_spin" ->
             /\ spinnum' = spinnum - 1
             /\ UNCHANGED <<openPc, fileRefs, useAfterFree>>
  /\ UNCHANGED <<busOnline, nFiles, chosenPeer, pushPc, pushCount,
                 dialogOffline, pushOnCancel, budget>>

Next ==
  \/ BusFlips
  \/ MainRunsIdle
  \/ \E o \in Opens :
       \/ AppOpens(o)
       \/ WaitSucceeds(o)
       \/ WaitTimesOut(o)
       \/ DialogSelects(o)
       \/ DialogCancels(o)
       \/ WaitGroupFinishes(o)
       \/ \E f \in Files : PushStarts(o, f) \/ PushFinishes(o, f)

Spec == Init /\ [][Next]_vars

\* ---------------- Properties ----------------

TypeOK ==
  /\ busOnline \in BOOLEAN
  /\ \A o \in Opens : openPc[o] \in {"unused", "waiting", "idle_err", "idle_ok", "dialog", "pushing", "wait_unref", "done"}
  /\ \A o \in Opens : chosenPeer[o] \in {"none"} \cup Peers

AllIdle ==
  /\ mainQ = <<>>
  /\ \A o \in Opens : openPc[o] \in {"unused", "done"}

\* 1. No GFile is ever read by pushFile or unref'd when its refcount is <= 0.
NoUseAfterFree == ~useAfterFree

\* 2. Once an open workflow finishes (via timeout, cancel, or pushes finishing)
\* and mainQ drains, every opened GFile has refcount == 0 (no leaks).
NoFileRefLeak ==
  (mainQ = <<>>) =>
    \A o \in Opens : (openPc[o] = "done") =>
      \A f \in Files : fileRefs[o][f] = 0

\* 3. Select dialog never shows without an online status from Bus.Online.
NoDialogBeforeOnline == ~dialogOffline

\* 4. When all pushes and mainQ callbacks have settled, spinnum is 0 and never negative.
SpinnerBalanced ==
  /\ spinnum >= 0
  /\ (mainQ = <<>> /\ \A o \in Opens : \A f \in Files : pushPc[o][f] # "reading") => spinnum = 0

\* 5. Each opened file is pushed exactly once to the chosen peer, and Cancel pushes nothing.
PushesMatchSelection ==
  /\ ~pushOnCancel
  /\ \A o \in Opens :
       (openPc[o] = "done" /\ chosenPeer[o] # "none") =>
         \A f \in ActiveFiles(o) :
           /\ pushCount[o][f][chosenPeer[o]] = 1
           /\ \A p \in Peers \ {chosenPeer[o]} : pushCount[o][f][p] = 0
=============================================================================
