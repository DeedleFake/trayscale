-------------------------- MODULE GObjectLifecycle --------------------------
\* Go-backed GObject widget subclass lifecycle (internal/gobj/gobj.go) and
\* GLib/purego callback & user-data registries (internal/gutil/dispatch.go,
\* internal/gutil/data.go).
\*
\* Part = "class":
\*   Class[T].New floating/self-sunk/plain reference handling, init binding
\*   template children and inserting into instances[p], re-entrant GObject
\*   dispose latching disposed so Disposer.Dispose() runs once while template
\*   children are alive before chaining to parent dispose, finalize deleting
\*   instances[p], and Lookup.
\*
\* Part = "gutil":
\*   gutil.objs signal handlers & OnFinalize weak-reference cleanup, shared
\*   purego callback slots per signal (not per connection), dispatch stopping
\*   on true, and gutil.data Hold/Release/FreeData across concurrent IdleAdd,
\*   Async, and NewCustomSorter.
EXTENDS Naturals, Sequences, FiniteSets

CONSTANTS
  Part,                    \* "class" or "gutil"
  MaxOps,
  \* Code facts for internal/gobj/gobj.go:
  NewSinksFloating,        \* gobj:218-221 o.IsFloating() -> o.RefSink().Unref()
  NewDropsSinkExtraRef,    \* gobj:221 .Unref() drops puregotk's extra ref from RefSink
  NewRefsSelfSunk,         \* gobj:222-225 InitiallyUnowned (already sunk, e.g. GtkWindow) -> o.Ref()
  InitBindsChildren,       \* gobj:159-177 init fills template child fields
  DisposeLatched,          \* gobj:189-192 first := inst != nil && !inst.disposed; inst.disposed = true
  DisposeBeforeParent,     \* gobj:194-203 d.Dispose() runs before c.parent.GetDispose()(o)
  FinalizeDeletesInstance, \* gobj:207-209 finalize deletes o.GoPointer() from c.instances
  LookupChecksMap,         \* gobj:231-252 Lookup returns only live instances of T
  \* Code facts for internal/gutil/dispatch.go & data.go:
  WeakRefAddedOnce,        \* dispatch:45-50 WeakRef(&finalizeNotify, 0) called only when obj is new in objs
  SharedCallbackPerSignal, \* dispatch:113,153 sharedFor reuses one callback slot per signal key
  ConnectOncePerObjSig,    \* dispatch:110,150 connect() called only when first handler for (obj, key)
  FinalizeDropsEntry,      \* dispatch:31-32 finalizeNotify deletes objs.m[obj]
  FinalizeRunsFinalizers,  \* dispatch:34-38 finalizeNotify calls every f in h.finalizers
  IdleReleasesData,        \* data:55-58 idle calls Release[func()](id)()
  FreeDataDeletesEntry     \* data:49-53 FreeData deletes data.m[id]

\* Part = "class" objects: "row" (AdwBin, floating) and "win" (GtkWindow, self-sunk InitiallyUnowned)
WidgetKinds == {"row", "win"}

\* Part = "gutil" objects & signals
GObjs == {"O1", "O2"}
Signals == {"S1", "S2"}

VARIABLES
  \* -------- Part = "class" state --------
  wAllocated,     \* [WidgetKinds -> BOOLEAN]
  wRefs,          \* [WidgetKinds -> Int] total GObject strong refcount
  wFloating,      \* [WidgetKinds -> BOOLEAN]
  wCallerOwns,    \* [WidgetKinds -> BOOLEAN] caller holds 1 ref
  wParentOwns,    \* [WidgetKinds -> BOOLEAN] box (for row) or GTK window list (for win) holds 1 ref
  wChildrenBound, \* [WidgetKinds -> BOOLEAN]
  wChildrenAlive, \* [WidgetKinds -> BOOLEAN] template children still alive
  wInInstances,   \* [WidgetKinds -> BOOLEAN] present in c.instances
  wDisposedFlag,  \* [WidgetKinds -> BOOLEAN] inst.disposed
  wDisposeCount,  \* [WidgetKinds -> Nat] how many times Disposer.Dispose() ran
  wDisposeDeadCh, \* ghost: TRUE if Disposer.Dispose() ran after parent dispose freed children
  wFinalized,     \* [WidgetKinds -> BOOLEAN]
  wUseAfterFree,  \* ghost: TRUE if unref/dispose touched finalized object

  \* -------- Part = "gutil" state --------
  gAlive,         \* [GObjs -> BOOLEAN]
  gWeakRefs,      \* [GObjs -> Nat] number of WeakRefs attached to each obj
  gInObjs,        \* [GObjs -> BOOLEAN] present in gutil.objs.m
  gHandlers,      \* [GObjs -> [Signals -> Nat]] number of Go handlers registered
  gGtkConnected,  \* [GObjs -> [Signals -> Nat]] number of GTK signal connections attached
  gFinalizers,    \* [GObjs -> Nat] number of OnFinalize callbacks registered
  gFinRan,        \* [GObjs -> Nat] number of finalizers that actually ran
  gSharedSlots,   \* Nat: purego callback slots allocated
  gSharedKeys,    \* SUBSET Signals: signals already in gutil.shared.m
  gDataIdle,      \* Nat: IdleAdd entries currently in gutil.data.m
  gDataSorters,   \* Nat: CustomSorter entries currently in gutil.data.m
  gLiveSorters,   \* Nat: live GtkCustomSorter objects
  gIdlePending,   \* Nat: idle sources queued in GLib main loop
  gIdleRan,       \* Nat: idle callbacks executed
  gIdleQueued,    \* Nat: total IdleAdd calls made
  gEmitBad,       \* ghost: TRUE if emitting a signal invoked wrong count of handlers

  ops

vars == <<
  wAllocated, wRefs, wFloating, wCallerOwns, wParentOwns, wChildrenBound,
  wChildrenAlive, wInInstances, wDisposedFlag, wDisposeCount, wDisposeDeadCh,
  wFinalized, wUseAfterFree,
  gAlive, gWeakRefs, gInObjs, gHandlers, gGtkConnected, gFinalizers, gFinRan,
  gSharedSlots, gSharedKeys, gDataIdle, gDataSorters, gLiveSorters,
  gIdlePending, gIdleRan, gIdleQueued, gEmitBad, ops
>>

Init ==
  /\ wAllocated = [w \in WidgetKinds |-> FALSE]
  /\ wRefs = [w \in WidgetKinds |-> 0]
  /\ wFloating = [w \in WidgetKinds |-> FALSE]
  /\ wCallerOwns = [w \in WidgetKinds |-> FALSE]
  /\ wParentOwns = [w \in WidgetKinds |-> FALSE]
  /\ wChildrenBound = [w \in WidgetKinds |-> FALSE]
  /\ wChildrenAlive = [w \in WidgetKinds |-> FALSE]
  /\ wInInstances = [w \in WidgetKinds |-> FALSE]
  /\ wDisposedFlag = [w \in WidgetKinds |-> FALSE]
  /\ wDisposeCount = [w \in WidgetKinds |-> 0]
  /\ wDisposeDeadCh = FALSE
  /\ wFinalized = [w \in WidgetKinds |-> FALSE]
  /\ wUseAfterFree = FALSE
  /\ gAlive = [o \in GObjs |-> TRUE]
  /\ gWeakRefs = [o \in GObjs |-> 0]
  /\ gInObjs = [o \in GObjs |-> FALSE]
  /\ gHandlers = [o \in GObjs |-> [s \in Signals |-> 0]]
  /\ gGtkConnected = [o \in GObjs |-> [s \in Signals |-> 0]]
  /\ gFinalizers = [o \in GObjs |-> 0]
  /\ gFinRan = [o \in GObjs |-> 0]
  /\ gSharedSlots = 0
  /\ gSharedKeys = {}
  /\ gDataIdle = 0
  /\ gDataSorters = 0
  /\ gLiveSorters = 0
  /\ gIdlePending = 0
  /\ gIdleRan = 0
  /\ gIdleQueued = 0
  /\ gEmitBad = FALSE
  /\ ops = 0

\* ---------------- Part = "class" actions (gobj.go) ----------------

\* Helper for running Class[T].dispose(o) (gobj:185-204).
RunDispose(w) ==
  LET first == wInInstances[w] /\ (~wDisposedFlag[w] \/ ~DisposeLatched)
      \* If DisposeBeforeParent is FALSE, parent runs first and frees template children.
      deadCh == first /\ (~DisposeBeforeParent \/ ~wChildrenAlive[w])
  IN [
    disposedFlag |-> wDisposedFlag[w] \/ first,
    dispCount    |-> wDisposeCount[w] + (IF first THEN 1 ELSE 0),
    deadCh       |-> deadCh,
    chAlive      |-> FALSE
  ]

\* Class[T].New() (gobj:215-229) + init (gobj:152-183).
ClassNew(w) ==
  /\ Part = "class"
  /\ ~wAllocated[w]
  /\ ops < MaxOps
  /\ ops' = ops + 1
  /\ wAllocated' = [wAllocated EXCEPT ![w] = TRUE]
  /\ wCallerOwns' = [wCallerOwns EXCEPT ![w] = TRUE]
  /\ wChildrenBound' = [wChildrenBound EXCEPT ![w] = InitBindsChildren]
  /\ wChildrenAlive' = [wChildrenAlive EXCEPT ![w] = TRUE]
  /\ wInInstances' = [wInInstances EXCEPT ![w] = TRUE]
  /\ IF w = "row"
     THEN \* Initially floating (1 floating ref, no parent yet).
          /\ wParentOwns' = [wParentOwns EXCEPT ![w] = FALSE]
          /\ wFloating' = [wFloating EXCEPT ![w] = ~NewSinksFloating]
          /\ wRefs' = [wRefs EXCEPT ![w] =
               IF NewSinksFloating THEN (IF NewDropsSinkExtraRef THEN 1 ELSE 2) ELSE 1]
     ELSE \* GtkWindow: InitiallyUnowned already sunk by GTK's own init (1 ref held by GTK window list).
          /\ wParentOwns' = [wParentOwns EXCEPT ![w] = TRUE]
          /\ wFloating' = [wFloating EXCEPT ![w] = FALSE]
          /\ wRefs' = [wRefs EXCEPT ![w] = IF NewRefsSelfSunk THEN 2 ELSE 1]
  /\ UNCHANGED <<wDisposedFlag, wDisposeCount, wDisposeDeadCh, wFinalized, wUseAfterFree,
                 gAlive, gWeakRefs, gInObjs, gHandlers, gGtkConnected, gFinalizers, gFinRan,
                 gSharedSlots, gSharedKeys, gDataIdle, gDataSorters, gLiveSorters,
                 gIdlePending, gIdleRan, gIdleQueued, gEmitBad>>

\* Parenting a row into a GtkBox: box calls ref_sink (takes floating ref without incrementing,
\* or increments strong ref if non-floating).
RowParent ==
  /\ Part = "class"
  /\ wAllocated["row"] /\ ~wFinalized["row"] /\ wCallerOwns["row"] /\ ~wParentOwns["row"]
  /\ ops < MaxOps
  /\ ops' = ops + 1
  /\ wParentOwns' = [wParentOwns EXCEPT !["row"] = TRUE]
  /\ IF wFloating["row"]
     THEN /\ wFloating' = [wFloating EXCEPT !["row"] = FALSE]
          /\ UNCHANGED wRefs
     ELSE /\ wRefs' = [wRefs EXCEPT !["row"] = @ + 1]
          /\ UNCHANGED wFloating
  /\ UNCHANGED <<wAllocated, wCallerOwns, wChildrenBound, wChildrenAlive, wInInstances,
                 wDisposedFlag, wDisposeCount, wDisposeDeadCh, wFinalized, wUseAfterFree,
                 gAlive, gWeakRefs, gInObjs, gHandlers, gGtkConnected, gFinalizers, gFinRan,
                 gSharedSlots, gSharedKeys, gDataIdle, gDataSorters, gLiveSorters,
                 gIdlePending, gIdleRan, gIdleQueued, gEmitBad>>

\* Helper for dropping one reference (by parent/GTK destroy or caller Unref).
DropRef(w, isCaller) ==
  LET newRefs == wRefs[w] - 1
      uaf     == wRefs[w] <= 0 \/ wFinalized[w]
      dies    == ~uaf /\ newRefs = 0
      d       == RunDispose(w)
  IN
  /\ wUseAfterFree' = (wUseAfterFree \/ uaf)
  /\ wRefs' = [wRefs EXCEPT ![w] = newRefs]
  /\ IF isCaller
     THEN /\ wCallerOwns' = [wCallerOwns EXCEPT ![w] = FALSE]
          /\ UNCHANGED wParentOwns
     ELSE /\ wParentOwns' = [wParentOwns EXCEPT ![w] = FALSE]
          /\ UNCHANGED wCallerOwns
  /\ IF dies
     THEN /\ wDisposedFlag' = [wDisposedFlag EXCEPT ![w] = d.disposedFlag]
          /\ wDisposeCount' = [wDisposeCount EXCEPT ![w] = d.dispCount]
          /\ wDisposeDeadCh' = (wDisposeDeadCh \/ d.deadCh)
          /\ wChildrenAlive' = [wChildrenAlive EXCEPT ![w] = d.chAlive]
          /\ wFinalized' = [wFinalized EXCEPT ![w] = TRUE]
          /\ wInInstances' = [wInInstances EXCEPT ![w] = IF FinalizeDeletesInstance THEN FALSE ELSE @]
     ELSE UNCHANGED <<wDisposedFlag, wDisposeCount, wDisposeDeadCh, wChildrenAlive,
                      wFinalized, wInInstances>>

\* Unparenting row from box, or GTK destroying window (which runs dispose & drops GTK's ref).
ParentDrops(w) ==
  /\ Part = "class"
  /\ wAllocated[w] /\ wParentOwns[w]
  /\ ops < MaxOps
  /\ ops' = ops + 1
  /\ IF w = "win" /\ ~wFinalized["win"] /\ wRefs["win"] > 1
     THEN \* gtk_window_destroy runs dispose while refcount > 1, then drops GTK's ref
          LET d == RunDispose("win") IN
          /\ wParentOwns' = [wParentOwns EXCEPT !["win"] = FALSE]
          /\ wRefs' = [wRefs EXCEPT !["win"] = @ - 1]
          /\ wDisposedFlag' = [wDisposedFlag EXCEPT !["win"] = d.disposedFlag]
          /\ wDisposeCount' = [wDisposeCount EXCEPT !["win"] = d.dispCount]
          /\ wDisposeDeadCh' = (wDisposeDeadCh \/ d.deadCh)
          /\ wChildrenAlive' = [wChildrenAlive EXCEPT !["win"] = d.chAlive]
          /\ UNCHANGED <<wCallerOwns, wFinalized, wInInstances, wUseAfterFree>>
     ELSE DropRef(w, FALSE)
  /\ UNCHANGED <<wAllocated, wFloating, wChildrenBound,
                 gAlive, gWeakRefs, gInObjs, gHandlers, gGtkConnected, gFinalizers, gFinRan,
                 gSharedSlots, gSharedKeys, gDataIdle, gDataSorters, gLiveSorters,
                 gIdlePending, gIdleRan, gIdleQueued, gEmitBad>>

CallerDrops(w) ==
  /\ Part = "class"
  /\ wAllocated[w] /\ wCallerOwns[w]
  /\ ops < MaxOps
  /\ ops' = ops + 1
  /\ DropRef(w, TRUE)
  /\ UNCHANGED <<wAllocated, wFloating, wChildrenBound,
                 gAlive, gWeakRefs, gInObjs, gHandlers, gGtkConnected, gFinalizers, gFinRan,
                 gSharedSlots, gSharedKeys, gDataIdle, gDataSorters, gLiveSorters,
                 gIdlePending, gIdleRan, gIdleQueued, gEmitBad>>

\* GObject documented re-entrant g_object_run_dispose on a live instance.
EarlyDispose(w) ==
  /\ Part = "class"
  /\ wAllocated[w] /\ ~wFinalized[w]
  /\ ops < MaxOps
  /\ ops' = ops + 1
  /\ LET d == RunDispose(w) IN
     /\ wDisposedFlag' = [wDisposedFlag EXCEPT ![w] = d.disposedFlag]
     /\ wDisposeCount' = [wDisposeCount EXCEPT ![w] = d.dispCount]
     /\ wDisposeDeadCh' = (wDisposeDeadCh \/ d.deadCh)
     /\ wChildrenAlive' = [wChildrenAlive EXCEPT ![w] = d.chAlive]
  /\ UNCHANGED <<wAllocated, wRefs, wFloating, wCallerOwns, wParentOwns, wChildrenBound,
                 wInInstances, wFinalized, wUseAfterFree,
                 gAlive, gWeakRefs, gInObjs, gHandlers, gGtkConnected, gFinalizers, gFinRan,
                 gSharedSlots, gSharedKeys, gDataIdle, gDataSorters, gLiveSorters,
                 gIdlePending, gIdleRan, gIdleQueued, gEmitBad>>

\* ---------------- Part = "gutil" actions (dispatch.go, data.go) ----------------

\* gutil.Connect / ConnectNotify (dispatch:65-72, 106-162).
GutilConnect(o, s) ==
  /\ Part = "gutil"
  /\ gAlive[o]
  /\ gHandlers[o][s] < 2
  /\ ops < MaxOps
  /\ ops' = ops + 1
  /\ LET newObj == ~gInObjs[o]
         firstForSig == gHandlers[o][s] = 0
         doesConnect == firstForSig \/ ~ConnectOncePerObjSig
         needsSlot == doesConnect /\ (~SharedCallbackPerSignal \/ s \notin gSharedKeys)
     IN
     /\ gInObjs' = [gInObjs EXCEPT ![o] = TRUE]
     /\ gWeakRefs' = [gWeakRefs EXCEPT ![o] = IF newObj \/ ~WeakRefAddedOnce THEN @ + 1 ELSE @]
     /\ gHandlers' = [gHandlers EXCEPT ![o][s] = @ + 1]
     /\ gGtkConnected' = [gGtkConnected EXCEPT ![o][s] = IF doesConnect THEN @ + 1 ELSE @]
     /\ gSharedSlots' = gSharedSlots + (IF needsSlot THEN 1 ELSE 0)
     /\ gSharedKeys' = IF doesConnect THEN gSharedKeys \cup {s} ELSE gSharedKeys
  /\ UNCHANGED <<wAllocated, wRefs, wFloating, wCallerOwns, wParentOwns, wChildrenBound,
                 wChildrenAlive, wInInstances, wDisposedFlag, wDisposeCount, wDisposeDeadCh,
                 wFinalized, wUseAfterFree, gAlive, gFinalizers, gFinRan,
                 gDataIdle, gDataSorters, gLiveSorters, gIdlePending, gIdleRan, gIdleQueued, gEmitBad>>

\* gutil.OnFinalize (dispatch:56-61).
GutilOnFinalize(o) ==
  /\ Part = "gutil"
  /\ gAlive[o]
  /\ gFinalizers[o] < 2
  /\ ops < MaxOps
  /\ ops' = ops + 1
  /\ LET newObj == ~gInObjs[o] IN
     /\ gInObjs' = [gInObjs EXCEPT ![o] = TRUE]
     /\ gWeakRefs' = [gWeakRefs EXCEPT ![o] = IF newObj \/ ~WeakRefAddedOnce THEN @ + 1 ELSE @]
     /\ gFinalizers' = [gFinalizers EXCEPT ![o] = @ + 1]
  /\ UNCHANGED <<wAllocated, wRefs, wFloating, wCallerOwns, wParentOwns, wChildrenBound,
                 wChildrenAlive, wInInstances, wDisposedFlag, wDisposeCount, wDisposeDeadCh,
                 wFinalized, wUseAfterFree, gAlive, gHandlers, gGtkConnected, gFinRan,
                 gSharedSlots, gSharedKeys, gDataIdle, gDataSorters, gLiveSorters,
                 gIdlePending, gIdleRan, gIdleQueued, gEmitBad>>

\* Emitting signal s on o runs each connected GTK callback, which dispatches gHandlers[o][s].
GutilEmit(o, s) ==
  /\ Part = "gutil"
  /\ gAlive[o]
  /\ ops < MaxOps
  /\ ops' = ops + 1
  /\ LET invoked == gGtkConnected[o][s] * gHandlers[o][s] IN
     gEmitBad' = (gEmitBad \/ (invoked # gHandlers[o][s]))
  /\ UNCHANGED <<wAllocated, wRefs, wFloating, wCallerOwns, wParentOwns, wChildrenBound,
                 wChildrenAlive, wInInstances, wDisposedFlag, wDisposeCount, wDisposeDeadCh,
                 wFinalized, wUseAfterFree, gAlive, gWeakRefs, gInObjs, gHandlers, gGtkConnected,
                 gFinalizers, gFinRan, gSharedSlots, gSharedKeys, gDataIdle, gDataSorters,
                 gLiveSorters, gIdlePending, gIdleRan, gIdleQueued>>

\* Object o is finalized: GLib runs finalizeNotify for each weak ref (dispatch:29-39).
GutilFinalize(o) ==
  /\ Part = "gutil"
  /\ gAlive[o]
  /\ ops < MaxOps
  /\ ops' = ops + 1
  /\ gAlive' = [gAlive EXCEPT ![o] = FALSE]
  /\ IF gWeakRefs[o] > 0 /\ gInObjs[o]
     THEN /\ gInObjs' = [gInObjs EXCEPT ![o] = IF FinalizeDropsEntry THEN FALSE ELSE TRUE]
          /\ gFinRan' = [gFinRan EXCEPT ![o] =
               IF FinalizeRunsFinalizers
               THEN (IF FinalizeDropsEntry THEN gFinalizers[o] ELSE gWeakRefs[o] * gFinalizers[o])
               ELSE 0]
     ELSE UNCHANGED <<gInObjs, gFinRan>>
  /\ gWeakRefs' = [gWeakRefs EXCEPT ![o] = 0]
  /\ UNCHANGED <<wAllocated, wRefs, wFloating, wCallerOwns, wParentOwns, wChildrenBound,
                 wChildrenAlive, wInInstances, wDisposedFlag, wDisposeCount, wDisposeDeadCh,
                 wFinalized, wUseAfterFree, gHandlers, gGtkConnected, gFinalizers,
                 gSharedSlots, gSharedKeys, gDataIdle, gDataSorters, gLiveSorters,
                 gIdlePending, gIdleRan, gIdleQueued, gEmitBad>>

\* gutil.IdleAdd (data:62-64) from main or worker goroutine.
GutilIdleAdd ==
  /\ Part = "gutil"
  /\ ops < MaxOps
  /\ ops' = ops + 1
  /\ gDataIdle' = gDataIdle + 1
  /\ gIdlePending' = gIdlePending + 1
  /\ gIdleQueued' = gIdleQueued + 1
  /\ UNCHANGED <<wAllocated, wRefs, wFloating, wCallerOwns, wParentOwns, wChildrenBound,
                 wChildrenAlive, wInInstances, wDisposedFlag, wDisposeCount, wDisposeDeadCh,
                 wFinalized, wUseAfterFree, gAlive, gWeakRefs, gInObjs, gHandlers, gGtkConnected,
                 gFinalizers, gFinRan, gSharedSlots, gSharedKeys, gDataSorters, gLiveSorters,
                 gIdleRan, gEmitBad>>

\* Main loop runs one queued idle callback (data:55-58).
GutilIdleRun ==
  /\ Part = "gutil"
  /\ gIdlePending > 0
  /\ gIdlePending' = gIdlePending - 1
  /\ gIdleRan' = gIdleRan + 1
  /\ gDataIdle' = IF IdleReleasesData THEN gDataIdle - 1 ELSE gDataIdle
  /\ UNCHANGED <<wAllocated, wRefs, wFloating, wCallerOwns, wParentOwns, wChildrenBound,
                 wChildrenAlive, wInInstances, wDisposedFlag, wDisposeCount, wDisposeDeadCh,
                 wFinalized, wUseAfterFree, gAlive, gWeakRefs, gInObjs, gHandlers, gGtkConnected,
                 gFinalizers, gFinRan, gSharedSlots, gSharedKeys, gDataSorters, gLiveSorters,
                 gIdleQueued, gEmitBad, ops>>

\* gutil.NewCustomSorter (data:90-92) and destroying it (FreeData, data:49-53).
GutilNewSorter ==
  /\ Part = "gutil"
  /\ gLiveSorters < 2
  /\ ops < MaxOps
  /\ ops' = ops + 1
  /\ gLiveSorters' = gLiveSorters + 1
  /\ gDataSorters' = gDataSorters + 1
  /\ UNCHANGED <<wAllocated, wRefs, wFloating, wCallerOwns, wParentOwns, wChildrenBound,
                 wChildrenAlive, wInInstances, wDisposedFlag, wDisposeCount, wDisposeDeadCh,
                 wFinalized, wUseAfterFree, gAlive, gWeakRefs, gInObjs, gHandlers, gGtkConnected,
                 gFinalizers, gFinRan, gSharedSlots, gSharedKeys, gDataIdle,
                 gIdlePending, gIdleRan, gIdleQueued, gEmitBad>>

GutilDestroySorter ==
  /\ Part = "gutil"
  /\ gLiveSorters > 0
  /\ gLiveSorters' = gLiveSorters - 1
  /\ gDataSorters' = IF FreeDataDeletesEntry THEN gDataSorters - 1 ELSE gDataSorters
  /\ UNCHANGED <<wAllocated, wRefs, wFloating, wCallerOwns, wParentOwns, wChildrenBound,
                 wChildrenAlive, wInInstances, wDisposedFlag, wDisposeCount, wDisposeDeadCh,
                 wFinalized, wUseAfterFree, gAlive, gWeakRefs, gInObjs, gHandlers, gGtkConnected,
                 gFinalizers, gFinRan, gSharedSlots, gSharedKeys, gDataIdle,
                 gIdlePending, gIdleRan, gIdleQueued, gEmitBad, ops>>

Next ==
  \/ \E w \in WidgetKinds : ClassNew(w) \/ ParentDrops(w) \/ CallerDrops(w) \/ EarlyDispose(w)
  \/ RowParent
  \/ \E o \in GObjs : GutilOnFinalize(o) \/ GutilFinalize(o) \/
       (\E s \in Signals : GutilConnect(o, s) \/ GutilEmit(o, s))
  \/ GutilIdleAdd
  \/ GutilIdleRun
  \/ GutilNewSorter
  \/ GutilDestroySorter

Spec == Init /\ [][Next]_vars

\* ---------------- Properties ----------------

TypeOK ==
  /\ \A w \in WidgetKinds : wAllocated[w] \in BOOLEAN /\ wFinalized[w] \in BOOLEAN
  /\ \A o \in GObjs : gAlive[o] \in BOOLEAN

\* Class[T] properties:
TemplateBound ==
  (Part = "class") => \A w \in WidgetKinds : wAllocated[w] => wChildrenBound[w]

NewOwnsNonFloatingRef ==
  (Part = "class") => \A w \in WidgetKinds : wAllocated[w] => ~wFloating[w]

DisposeOnce ==
  (Part = "class") => \A w \in WidgetKinds :
    /\ wDisposeCount[w] <= 1
    /\ (wFinalized[w] => wDisposeCount[w] = 1)

ChildrenAliveInDispose == ~wDisposeDeadCh

FinalizedExactlyWhenUnowned ==
  (Part = "class") =>
    /\ ~wUseAfterFree
    /\ \A w \in WidgetKinds :
         wAllocated[w] => (wFinalized[w] <=> (~wCallerOwns[w] /\ ~wParentOwns[w]))

InstancesMatchesLive ==
  (Part = "class") =>
    /\ LookupChecksMap
    /\ \A w \in WidgetKinds :
         wAllocated[w] => (wInInstances[w] <=> ~wFinalized[w])

\* gutil properties:
HandlersRunOnce == ~gEmitBad

FinalizeDropsEntryInv ==
  (Part = "gutil") => \A o \in GObjs : (~gAlive[o]) => ~gInObjs[o]

FinalizersRunOnce ==
  (Part = "gutil") => \A o \in GObjs : (~gAlive[o]) => gFinRan[o] = gFinalizers[o]

CallbackSlotsBounded ==
  (Part = "gutil") => gSharedSlots <= Cardinality(Signals)

DataReleased ==
  (Part = "gutil") =>
    /\ gDataIdle = gIdlePending
    /\ gDataSorters = gLiveSorters
    /\ (gIdlePending = 0 => gIdleRan = gIdleQueued)
=============================================================================
