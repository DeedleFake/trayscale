---------------------------- MODULE StartStop ----------------------------
\* Lifecycle of tsutil.Start(ctx) (internal/tsutil/client.go:50-91):
\*   1. Subscribe via WatchIPNBus(watchCtx, ipn.NotifyInitialState) with
\*      defer watcher.Close().
\*   2. EditPrefs(WantRunning: true, WantRunningSet: true).
\*   3. Read watcher.Next() until ErrMessage, a terminal state (Running,
\*      NeedsLogin, NeedsMachineAuth), or Stopped after seeing Starting.
\*
\* Each RPC, daemon notification burst, and Next() read is one atomic step.
EXTENDS Naturals, Sequences

CONSTANTS
  StartSubscribesFirst,            \* client:54-66 WatchIPNBus before EditPrefs
  StartClosesWatcher,              \* client:58 defer watcher.Close()
  StartHandlesErrMessage,          \* client:74-76 ErrMessage returns error
  StartHandlesTerminalStates,      \* client:81 Running, NeedsLogin, NeedsMachineAuth
  StartTracksStartingBeforeStopped \* client:83-88 sawStarting guards Stopped return

InitStates == {"Stopped", "Running", "NeedsLogin", "NeedsMachineAuth"}
Outcomes   == {"Running", "NeedsLogin", "NeedsMachineAuth", "StartingStopped", "Err"}

VARIABLES
  pc,                \* "init" | "watched" | "edited_no_watch" | "loop" | "done_ok" | "done_err"
  watcherOpen,       \* BOOLEAN: watcher needs Close()
  dState,            \* current daemon ipn.State
  outcome,           \* "none" | Outcomes (chosen once EditPrefs succeeds)
  daemonSettled,     \* BOOLEAN: daemon has emitted its final notification for this Start
  watchQ,            \* sequence of notifies buffered on watcher
  sawStarting,       \* BOOLEAN: Start observed ipn.Starting
  earlyStoppedReturn \* ghost: TRUE if Start returned nil on initial Stopped before Starting

vars == <<
  pc, watcherOpen, dState, outcome, daemonSettled,
  watchQ, sawStarting, earlyStoppedReturn
>>

Init ==
  /\ pc = "init"
  /\ watcherOpen = FALSE
  /\ dState \in InitStates
  /\ outcome = "none"
  /\ daemonSettled = (dState /= "Stopped")
  /\ watchQ = <<>>
  /\ sawStarting = FALSE
  /\ earlyStoppedReturn = FALSE

Enqueue(q, ev) == Append(q, ev)

OutcomeEvents(out) ==
  CASE out = "Running"          -> <<"Starting", "Running">>
    [] out = "NeedsLogin"       -> <<"Starting", "NeedsLogin">>
    [] out = "NeedsMachineAuth" -> <<"Starting", "NeedsMachineAuth">>
    [] out = "StartingStopped"  -> <<"Starting", "Stopped">>
    [] out = "Err"              -> <<"Err">>

FinalState(out) ==
  CASE out = "Running"          -> "Running"
    [] out = "NeedsLogin"       -> "NeedsLogin"
    [] out = "NeedsMachineAuth" -> "NeedsMachineAuth"
    [] out = "StartingStopped"  -> "Stopped"
    [] out = "Err"              -> "Stopped"

\* Subscribe-first path (StartSubscribesFirst = TRUE): client:54-58.
StartWatch ==
  /\ StartSubscribesFirst
  /\ pc = "init"
  /\ pc' = "watched"
  /\ watcherOpen' = TRUE
  /\ watchQ' = Enqueue(watchQ, dState)
  /\ UNCHANGED <<dState, outcome, daemonSettled, sawStarting, earlyStoppedReturn>>

StartWatchFail ==
  /\ StartSubscribesFirst
  /\ pc = "init"
  /\ pc' = "done_err"
  /\ UNCHANGED <<watcherOpen, dState, outcome, daemonSettled, watchQ, sawStarting, earlyStoppedReturn>>

StartEditAfterWatch ==
  /\ pc = "watched"
  /\ \/ /\ pc' = "done_err"
        /\ watcherOpen' = IF StartClosesWatcher THEN FALSE ELSE watcherOpen
        /\ UNCHANGED <<outcome>>
     \/ /\ pc' = "loop"
        /\ watcherOpen' = watcherOpen
        /\ outcome' \in (IF dState = "Stopped" THEN Outcomes ELSE {"none"})
  /\ UNCHANGED <<dState, daemonSettled, watchQ, sawStarting, earlyStoppedReturn>>

\* Bug path (StartSubscribesFirst = FALSE): EditPrefs runs before WatchIPNBus.
StartEditFirst ==
  /\ ~StartSubscribesFirst
  /\ pc = "init"
  /\ \/ /\ pc' = "done_err"
        /\ UNCHANGED <<outcome>>
     \/ /\ pc' = "edited_no_watch"
        /\ outcome' \in (IF dState = "Stopped" THEN Outcomes ELSE {"none"})
  /\ UNCHANGED <<watcherOpen, dState, daemonSettled, watchQ, sawStarting, earlyStoppedReturn>>

StartWatchLate ==
  /\ ~StartSubscribesFirst
  /\ pc = "edited_no_watch"
  /\ pc' = "loop"
  /\ watcherOpen' = TRUE
  /\ watchQ' = Enqueue(watchQ, dState)
  /\ UNCHANGED <<dState, outcome, daemonSettled, sawStarting, earlyStoppedReturn>>

\* Daemon emits the outcome notifications. If watcherOpen, all are delivered;
\* if watcher has not opened yet, only FinalState survives in dState.
DaemonEmits ==
  /\ outcome /= "none"
  /\ ~daemonSettled
  /\ dState' = FinalState(outcome)
  /\ daemonSettled' = TRUE
  /\ watchQ' = IF watcherOpen THEN watchQ \o OutcomeEvents(outcome) ELSE watchQ
  /\ UNCHANGED <<pc, watcherOpen, outcome, sawStarting, earlyStoppedReturn>>

\* watcher.Next() consumes the head notification (client:70-89).
StartNext ==
  /\ pc = "loop"
  /\ Len(watchQ) > 0
  /\ LET ev == Head(watchQ)
         rest == Tail(watchQ)
     IN /\ watchQ' = rest
        /\ CASE ev = "Err" ->
             IF StartHandlesErrMessage
             THEN /\ pc' = "done_err"
                  /\ watcherOpen' = IF StartClosesWatcher THEN FALSE ELSE watcherOpen
                  /\ UNCHANGED <<sawStarting, earlyStoppedReturn>>
             ELSE /\ UNCHANGED <<pc, watcherOpen, sawStarting, earlyStoppedReturn>>
           [] ev = "Running" ->
             /\ pc' = "done_ok"
             /\ watcherOpen' = IF StartClosesWatcher THEN FALSE ELSE watcherOpen
             /\ UNCHANGED <<sawStarting, earlyStoppedReturn>>
           [] ev \in {"NeedsLogin", "NeedsMachineAuth"} ->
             IF StartHandlesTerminalStates
             THEN /\ pc' = "done_ok"
                  /\ watcherOpen' = IF StartClosesWatcher THEN FALSE ELSE watcherOpen
                  /\ UNCHANGED <<sawStarting, earlyStoppedReturn>>
             ELSE /\ UNCHANGED <<pc, watcherOpen, sawStarting, earlyStoppedReturn>>
           [] ev = "Starting" ->
             /\ sawStarting' = TRUE
             /\ UNCHANGED <<pc, watcherOpen, earlyStoppedReturn>>
           [] ev = "Stopped" ->
             IF sawStarting
             THEN IF StartTracksStartingBeforeStopped
                  THEN /\ pc' = "done_ok"
                       /\ watcherOpen' = IF StartClosesWatcher THEN FALSE ELSE watcherOpen
                       /\ UNCHANGED <<sawStarting, earlyStoppedReturn>>
                  ELSE /\ UNCHANGED <<pc, watcherOpen, sawStarting, earlyStoppedReturn>>
             ELSE /\ UNCHANGED <<pc, watcherOpen, sawStarting, earlyStoppedReturn>>
  /\ UNCHANGED <<dState, outcome, daemonSettled>>

WatcherErrors ==
  /\ pc = "loop"
  /\ pc' = "done_err"
  /\ watcherOpen' = IF StartClosesWatcher THEN FALSE ELSE watcherOpen
  /\ UNCHANGED <<dState, outcome, daemonSettled, watchQ, sawStarting, earlyStoppedReturn>>

Idle ==
  /\ pc \in {"done_ok", "done_err"}
  /\ UNCHANGED vars

Next ==
  \/ StartWatch
  \/ StartWatchFail
  \/ StartEditAfterWatch
  \/ StartEditFirst
  \/ StartWatchLate
  \/ DaemonEmits
  \/ StartNext
  \/ WatcherErrors
  \/ Idle

Spec == Init /\ [][Next]_vars

TypeOK ==
  /\ pc \in {"init", "watched", "edited_no_watch", "loop", "done_ok", "done_err"}
  /\ watcherOpen \in BOOLEAN
  /\ dState \in InitStates
  /\ outcome \in ({"none"} \cup Outcomes)
  /\ daemonSettled \in BOOLEAN
  /\ sawStarting \in BOOLEAN
  /\ earlyStoppedReturn \in BOOLEAN

StartSettlesCleanly ==
  /\ ~(pc = "loop" /\ daemonSettled /\ watchQ = <<>>)
  /\ ~earlyStoppedReturn

StartClosesWatcherOnReturn ==
  (pc \in {"done_ok", "done_err"}) => ~watcherOpen

=============================================================================
