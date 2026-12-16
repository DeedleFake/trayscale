-------------------------- MODULE AppBusLifecycle --------------------------
\* Companion model to Connection.tla covering the remaining App & Bus state
\* machines in internal/ui/app.go, internal/tsutil/bus.go, and poller.go:
\*   - Part = "app": App.spinnum work spinner + onAppActivate/CloseRequest
\*     window lifecycle, one-shot operatorCheck latch, and hideWindow flag.
\*   - Part = "bus": watchState.apply delta folding (SelfChange clearing
\*     Peers/FileTargets on identity change), Bus.Online subscribe-before-check,
\*     and concurrent SetRunning serialized by runMu + unblocking on b.stopped.
EXTENDS Naturals, Sequences

CONSTANTS
  Part,                      \* "app" or "bus"
  MaxOps,
  \* Code facts read from internal/ui/app.go, internal/tsutil/bus.go, poller.go:
  OperatorCheckLatched,      \* app:277-282 if online && !a.operatorCheck { a.operatorCheck = true; ... }
  SpinPairsStopSpin,         \* app:90-106 spin increments spinnum, stopSpin decrements spinnum
  ActivateSyncsSpinner,      \* app:586-608 onAppActivate sets WorkSpinner visibility from a.spinnum (FALSE on master!)
  HideWindowConsumedOnce,    \* app:344-347 if hideWindow { hideWindow = false; return }
  SelfChangeClearsPeers,     \* poll:73-79 applySelfChange clears Peers & FileTargets when !sameSelfNode
  OnlineSubscribesFirst,     \* bus:240-243 Online takes signals() before checking latest.Load()
  SetRunningChecksStopped    \* bus:328,337 SetRunning selects on <-b.stopped when acquiring/releasing hold

Identities == {"id1", "id2"}

VARIABLES
  \* -------- Part = "app" state --------
  appOnline,      \* App.online
  isOperator,     \* current status.OperatorIsCurrent()
  opChecked,      \* App.operatorCheck
  opDialogCount,  \* ghost: how many times showOperatorDialog() ran
  winOpen,        \* a.win != nil
  workInFlight,   \* ghost: active pushFile/saveFile operations (0..2)
  spinnum,        \* App.spinnum
  spinnerVis,     \* WorkSpinner.GetVisible() when winOpen
  hideWin,        \* hideWindow CLI flag (consumed on first Activate)
  activates,      \* count of Activate signals
  mainQ,          \* IdleAdd queue ("spin" | "stop_spin")

  \* -------- Part = "bus" state --------
  busStopped,     \* b.stopped closed
  busIdentity,    \* current self identity in watchState
  busPeersOwner,  \* identity of peers currently in watchState.ipn.Peers ("none" | Identities)
  busTargetsOwn,  \* identity of FileTargets in watchState.ipn.FileTargets ("none" | Identities)
  busLatestOn,    \* b.latest.Online()
  busSeq,         \* monotonic published sequence number (busSignal chain position)
  onlineWaiterPc, \* "idle" | "subscribed" | "checked" | "returned"
  waiterSeq,      \* busSignal position captured by Bus.Online
  sr1Pc,          \* SetRunning caller 1: "idle" | "acquiring" | "running" | "releasing" | "done"
  sr2Pc,          \* SetRunning caller 2: "idle" | "acquiring" | "running" | "releasing" | "done"
  runMuHeldBy,    \* 0 (free) | 1 | 2
  holds,          \* Bus.Run holds count (0..1)
  srDeadlocked,   \* ghost: TRUE if SetRunning stuck waiting on b.holds after busStopped

  ops

vars == <<
  appOnline, isOperator, opChecked, opDialogCount, winOpen, workInFlight,
  spinnum, spinnerVis, hideWin, activates, mainQ,
  busStopped, busIdentity, busPeersOwner, busTargetsOwn, busLatestOn, busSeq,
  onlineWaiterPc, waiterSeq, sr1Pc, sr2Pc, runMuHeldBy, holds, srDeadlocked, ops
>>

Init ==
  /\ appOnline = FALSE
  /\ isOperator \in (IF Part = "app" THEN BOOLEAN ELSE {TRUE})
  /\ opChecked = FALSE
  /\ opDialogCount = 0
  /\ winOpen = FALSE
  /\ workInFlight = 0
  /\ spinnum = 0
  /\ spinnerVis = FALSE
  /\ hideWin \in (IF Part = "app" THEN BOOLEAN ELSE {FALSE})
  /\ activates = 0
  /\ mainQ = <<>>
  /\ busStopped = FALSE
  /\ busIdentity = "id1"
  /\ busPeersOwner = "id1"
  /\ busTargetsOwn = "id1"
  /\ busLatestOn = FALSE
  /\ busSeq = 0
  /\ onlineWaiterPc = "idle"
  /\ waiterSeq = 0
  /\ sr1Pc = "idle"
  /\ sr2Pc = "idle"
  /\ runMuHeldBy = 0
  /\ holds = 0
  /\ srDeadlocked = FALSE
  /\ ops = 0

\* ---------------- Part = "app" actions ----------------

\* showIPN transitions online <-> offline (app:262-295).
AppShowIPN ==
  /\ Part = "app"
  /\ ops < MaxOps
  /\ \E on \in BOOLEAN :
       /\ ops' = ops + 1
       /\ appOnline' = on
       /\ IF on /\ (~opChecked \/ ~OperatorCheckLatched)
          THEN /\ opChecked' = TRUE
               /\ opDialogCount' = opDialogCount + (IF ~isOperator THEN 1 ELSE 0)
          ELSE UNCHANGED <<opChecked, opDialogCount>>
  /\ UNCHANGED <<isOperator, winOpen, workInFlight, spinnum, spinnerVis, hideWin, activates, mainQ,
                 busStopped, busIdentity, busPeersOwner, busTargetsOwn, busLatestOn, busSeq,
                 onlineWaiterPc, waiterSeq, sr1Pc, sr2Pc, runMuHeldBy, holds, srDeadlocked>>

\* Work (saveFile/pushFile) starts -> calls a.spin() (app:90-97).
WorkStarts ==
  /\ Part = "app"
  /\ workInFlight < 2
  /\ ops < MaxOps
  /\ ops' = ops + 1
  /\ workInFlight' = workInFlight + 1
  /\ mainQ' = Append(mainQ, "spin")
  /\ UNCHANGED <<appOnline, isOperator, opChecked, opDialogCount, winOpen, spinnum, spinnerVis,
                 hideWin, activates,
                 busStopped, busIdentity, busPeersOwner, busTargetsOwn, busLatestOn, busSeq,
                 onlineWaiterPc, waiterSeq, sr1Pc, sr2Pc, runMuHeldBy, holds, srDeadlocked>>

\* Work finishes -> calls a.stopSpin() (app:99-106).
WorkFinishes ==
  /\ Part = "app"
  /\ workInFlight > 0
  /\ workInFlight' = workInFlight - 1
  /\ mainQ' = IF SpinPairsStopSpin THEN Append(mainQ, "stop_spin") ELSE mainQ
  /\ UNCHANGED <<appOnline, isOperator, opChecked, opDialogCount, winOpen, spinnum, spinnerVis,
                 hideWin, activates, ops,
                 busStopped, busIdentity, busPeersOwner, busTargetsOwn, busLatestOn, busSeq,
                 onlineWaiterPc, waiterSeq, sr1Pc, sr2Pc, runMuHeldBy, holds, srDeadlocked>>

\* Main loop runs one IdleAdd(spin/stopSpin).
AppRunsIdle ==
  /\ Part = "app"
  /\ mainQ # <<>>
  /\ LET ev == Head(mainQ)
         nextSpin == IF ev = "spin" THEN spinnum + 1 ELSE spinnum - 1
     IN
     /\ mainQ' = Tail(mainQ)
     /\ spinnum' = nextSpin
     /\ spinnerVis' = IF winOpen THEN (nextSpin > 0) ELSE spinnerVis
  /\ UNCHANGED <<appOnline, isOperator, opChecked, opDialogCount, winOpen, workInFlight,
                 hideWin, activates, ops,
                 busStopped, busIdentity, busPeersOwner, busTargetsOwn, busLatestOn, busSeq,
                 onlineWaiterPc, waiterSeq, sr1Pc, sr2Pc, runMuHeldBy, holds, srDeadlocked>>

\* GApplication::activate -> hideWindow check + onAppActivate (app:343-349, 528-608).
AppActivates ==
  /\ Part = "app"
  /\ ~winOpen
  /\ ops < MaxOps
  /\ ops' = ops + 1
  /\ activates' = activates + 1
  /\ IF hideWin
     THEN /\ hideWin' = IF HideWindowConsumedOnce THEN FALSE ELSE TRUE
          /\ UNCHANGED <<winOpen, spinnerVis>>
     ELSE /\ winOpen' = TRUE
          /\ spinnerVis' = IF ActivateSyncsSpinner THEN (spinnum > 0) ELSE FALSE
          /\ UNCHANGED hideWin
  /\ UNCHANGED <<appOnline, isOperator, opChecked, opDialogCount, workInFlight, spinnum, mainQ,
                 busStopped, busIdentity, busPeersOwner, busTargetsOwn, busLatestOn, busSeq,
                 onlineWaiterPc, waiterSeq, sr1Pc, sr2Pc, runMuHeldBy, holds, srDeadlocked>>

\* Window CloseRequest sets a.win = nil (app:587-594).
WindowCloses ==
  /\ Part = "app"
  /\ winOpen
  /\ ops < MaxOps
  /\ ops' = ops + 1
  /\ winOpen' = FALSE
  /\ spinnerVis' = FALSE
  /\ UNCHANGED <<appOnline, isOperator, opChecked, opDialogCount, workInFlight, spinnum,
                 hideWin, activates, mainQ,
                 busStopped, busIdentity, busPeersOwner, busTargetsOwn, busLatestOn, busSeq,
                 onlineWaiterPc, waiterSeq, sr1Pc, sr2Pc, runMuHeldBy, holds, srDeadlocked>>

\* ---------------- Part = "bus" actions ----------------

\* watchState.apply receives SelfChange with a new self node identity (poll:71-82, bus:434-439).
BusSelfChange ==
  /\ Part = "bus"
  /\ ~busStopped
  /\ ops < MaxOps
  /\ ops' = ops + 1
  /\ LET nextId == IF busIdentity = "id1" THEN "id2" ELSE "id1" IN
     /\ busIdentity' = nextId
     /\ busPeersOwner' = IF SelfChangeClearsPeers THEN "none" ELSE busPeersOwner
     /\ busTargetsOwn' = IF SelfChangeClearsPeers THEN "none" ELSE busTargetsOwn
  /\ UNCHANGED <<appOnline, isOperator, opChecked, opDialogCount, winOpen, workInFlight,
                 spinnum, spinnerVis, hideWin, activates, mainQ,
                 busStopped, busLatestOn, busSeq, onlineWaiterPc, waiterSeq,
                 sr1Pc, sr2Pc, runMuHeldBy, holds, srDeadlocked>>

\* Bus.publish updates latest and advances busSignal chain (bus:119-126).
BusPublishOnline ==
  /\ Part = "bus"
  /\ ~busStopped
  /\ holds = 0
  /\ ops < MaxOps
  /\ ops' = ops + 1
  /\ busLatestOn' = ~busLatestOn
  /\ busSeq' = busSeq + 1
  /\ UNCHANGED <<appOnline, isOperator, opChecked, opDialogCount, winOpen, workInFlight,
                 spinnum, spinnerVis, hideWin, activates, mainQ,
                 busStopped, busIdentity, busPeersOwner, busTargetsOwn,
                 onlineWaiterPc, waiterSeq, sr1Pc, sr2Pc, runMuHeldBy, holds, srDeadlocked>>

\* Bus.Online(ctx) step 1: subscribe (if OnlineSubscribesFirst) or check latest first.
OnlineWaiterStart ==
  /\ Part = "bus"
  /\ onlineWaiterPc = "idle"
  /\ ops < MaxOps
  /\ ops' = ops + 1
  /\ IF OnlineSubscribesFirst
     THEN /\ waiterSeq' = busSeq
          /\ onlineWaiterPc' = "subscribed"
     ELSE IF busLatestOn
          THEN /\ onlineWaiterPc' = "returned"
               /\ UNCHANGED waiterSeq
          ELSE /\ onlineWaiterPc' = "checked" \* checked latest=FALSE, hasn't subscribed yet!
               /\ UNCHANGED waiterSeq
  /\ UNCHANGED <<appOnline, isOperator, opChecked, opDialogCount, winOpen, workInFlight,
                 spinnum, spinnerVis, hideWin, activates, mainQ,
                 busStopped, busIdentity, busPeersOwner, busTargetsOwn, busLatestOn, busSeq,
                 sr1Pc, sr2Pc, runMuHeldBy, holds, srDeadlocked>>

\* Bus.Online(ctx) step 2: check latest (subscribe-first) or subscribe late (buggy order).
OnlineWaiterCheck ==
  /\ Part = "bus"
  /\ onlineWaiterPc \in {"subscribed", "checked"}
  /\ IF onlineWaiterPc = "subscribed"
     THEN IF busLatestOn
          THEN /\ onlineWaiterPc' = "returned"
               /\ UNCHANGED waiterSeq
          ELSE /\ onlineWaiterPc' = "blocked"
               /\ UNCHANGED waiterSeq
     ELSE \* Buggy order: subscribes NOW, missing any publish that happened after checking latest!
          /\ waiterSeq' = busSeq
          /\ onlineWaiterPc' = "blocked"
  /\ UNCHANGED <<appOnline, isOperator, opChecked, opDialogCount, winOpen, workInFlight,
                 spinnum, spinnerVis, hideWin, activates, mainQ,
                 busStopped, busIdentity, busPeersOwner, busTargetsOwn, busLatestOn, busSeq,
                 sr1Pc, sr2Pc, runMuHeldBy, holds, srDeadlocked, ops>>

\* Bus.Online(ctx) wakes from <-ch when busSignal advances (waiterSeq < busSeq).
OnlineWaiterWake ==
  /\ Part = "bus"
  /\ onlineWaiterPc = "blocked"
  /\ waiterSeq < busSeq
  /\ waiterSeq' = busSeq
  /\ onlineWaiterPc' = "subscribed"
  /\ UNCHANGED <<appOnline, isOperator, opChecked, opDialogCount, winOpen, workInFlight,
                 spinnum, spinnerVis, hideWin, activates, mainQ,
                 busStopped, busIdentity, busPeersOwner, busTargetsOwn, busLatestOn, busSeq,
                 sr1Pc, sr2Pc, runMuHeldBy, holds, srDeadlocked, ops>>

\* Two concurrent SetRunning callers serialized by runMu (bus:319-348).
SRStart(id) ==
  /\ Part = "bus"
  /\ runMuHeldBy = 0
  /\ (IF id = 1 THEN sr1Pc ELSE sr2Pc) = "idle"
  /\ ops < MaxOps
  /\ ops' = ops + 1
  /\ runMuHeldBy' = id
  /\ IF id = 1 THEN sr1Pc' = "acquiring" /\ UNCHANGED sr2Pc
               ELSE sr2Pc' = "acquiring" /\ UNCHANGED sr1Pc
  /\ UNCHANGED <<appOnline, isOperator, opChecked, opDialogCount, winOpen, workInFlight,
                 spinnum, spinnerVis, hideWin, activates, mainQ,
                 busStopped, busIdentity, busPeersOwner, busTargetsOwn, busLatestOn, busSeq,
                 onlineWaiterPc, waiterSeq, holds, srDeadlocked>>

SRAcquire(id) ==
  /\ Part = "bus"
  /\ runMuHeldBy = id
  /\ (IF id = 1 THEN sr1Pc ELSE sr2Pc) = "acquiring"
  /\ IF busStopped
     THEN IF SetRunningChecksStopped
          THEN /\ runMuHeldBy' = 0
               /\ IF id = 1 THEN sr1Pc' = "done" /\ UNCHANGED sr2Pc
                            ELSE sr2Pc' = "done" /\ UNCHANGED sr1Pc
               /\ UNCHANGED <<holds, srDeadlocked>>
          ELSE /\ srDeadlocked' = TRUE
               /\ UNCHANGED <<runMuHeldBy, sr1Pc, sr2Pc, holds>>
     ELSE /\ holds' = holds + 1
          /\ IF id = 1 THEN sr1Pc' = "running" /\ UNCHANGED sr2Pc
                       ELSE sr2Pc' = "running" /\ UNCHANGED sr1Pc
          /\ UNCHANGED <<runMuHeldBy, srDeadlocked>>
  /\ UNCHANGED <<appOnline, isOperator, opChecked, opDialogCount, winOpen, workInFlight,
                 spinnum, spinnerVis, hideWin, activates, mainQ,
                 busStopped, busIdentity, busPeersOwner, busTargetsOwn, busLatestOn, busSeq,
                 onlineWaiterPc, waiterSeq, ops>>

SRRelease(id) ==
  /\ Part = "bus"
  /\ runMuHeldBy = id
  /\ (IF id = 1 THEN sr1Pc ELSE sr2Pc) = "running"
  /\ IF busStopped
     THEN IF SetRunningChecksStopped
          THEN /\ runMuHeldBy' = 0
               /\ IF id = 1 THEN sr1Pc' = "done" /\ UNCHANGED sr2Pc
                            ELSE sr2Pc' = "done" /\ UNCHANGED sr1Pc
               /\ UNCHANGED <<holds, srDeadlocked>>
          ELSE /\ srDeadlocked' = TRUE
               /\ UNCHANGED <<runMuHeldBy, sr1Pc, sr2Pc, holds>>
     ELSE /\ holds' = holds - 1
          /\ runMuHeldBy' = 0
          /\ IF id = 1 THEN sr1Pc' = "done" /\ UNCHANGED sr2Pc
                       ELSE sr2Pc' = "done" /\ UNCHANGED sr1Pc
          /\ UNCHANGED srDeadlocked
  /\ UNCHANGED <<appOnline, isOperator, opChecked, opDialogCount, winOpen, workInFlight,
                 spinnum, spinnerVis, hideWin, activates, mainQ,
                 busStopped, busIdentity, busPeersOwner, busTargetsOwn, busLatestOn, busSeq,
                 onlineWaiterPc, waiterSeq, ops>>

\* Bus.Run exits on ctx.Done() and closes b.stopped (bus:77).
BusStops ==
  /\ Part = "bus"
  /\ ~busStopped
  /\ ops < MaxOps
  /\ ops' = ops + 1
  /\ busStopped' = TRUE
  /\ UNCHANGED <<appOnline, isOperator, opChecked, opDialogCount, winOpen, workInFlight,
                 spinnum, spinnerVis, hideWin, activates, mainQ,
                 busIdentity, busPeersOwner, busTargetsOwn, busLatestOn, busSeq,
                 onlineWaiterPc, waiterSeq, sr1Pc, sr2Pc, runMuHeldBy, holds, srDeadlocked>>

Next ==
  \/ AppShowIPN
  \/ WorkStarts
  \/ WorkFinishes
  \/ AppRunsIdle
  \/ AppActivates
  \/ WindowCloses
  \/ BusSelfChange
  \/ BusPublishOnline
  \/ OnlineWaiterStart
  \/ OnlineWaiterCheck
  \/ OnlineWaiterWake
  \/ SRStart(1) \/ SRStart(2)
  \/ SRAcquire(1) \/ SRAcquire(2)
  \/ SRRelease(1) \/ SRRelease(2)
  \/ BusStops

Spec == Init /\ [][Next]_vars

\* ---------------- Properties ----------------

TypeOK ==
  /\ appOnline \in BOOLEAN /\ opChecked \in BOOLEAN /\ winOpen \in BOOLEAN
  /\ busStopped \in BOOLEAN /\ busIdentity \in Identities
  /\ holds \in {0, 1}

\* App properties:
OperatorCheckedOnce ==
  (Part = "app") =>
    /\ (isOperator => opDialogCount = 0)
    /\ (~isOperator => opDialogCount <= 1)

SpinCountsWork ==
  (Part = "app" /\ mainQ = <<>>) => spinnum = workInFlight

\* Opening the window while work is in flight should show the work spinner immediately
\* (known finding on master: onAppActivate never syncs WorkSpinner from a.spinnum).
SpinnerShownOnOpen ==
  (Part = "app" /\ mainQ = <<>> /\ winOpen) => (spinnerVis = (workInFlight > 0))

HideWindowOnlyFirstActivate ==
  (Part = "app" /\ activates >= 2) => ~hideWin

\* Bus properties:
WatchStateIdentityClearsPeers ==
  (Part = "bus") =>
    /\ (busPeersOwner \in {"none", busIdentity})
    /\ (busTargetsOwn \in {"none", busIdentity})

OnlineWaiterNeverMisses ==
  (Part = "bus" /\ onlineWaiterPc = "blocked" /\ busLatestOn) => (waiterSeq < busSeq)

SetRunningSerializedAndUnblocks ==
  (Part = "bus") =>
    /\ holds <= 1
    /\ ~srDeadlocked
    /\ (sr1Pc = "running" => sr2Pc # "running")
=============================================================================
