-------------------------- MODULE ProfilesFilesAux --------------------------
\* Companion model to ProfilesAndFiles.tla covering the four sub-machines left
\* out of the combined model's bounds so TLC stays fast while closing all gaps:
\*   - Part = "backoff": Profiles.fetchLoop (sources.go:77-163) and
\*     Files.filesRun (files.go:173-392) retryDelay / maxRetries backoff,
\*     ErrNoTaildrop passive wait, and await signal coalescing.
\*   - Part = "hold": Multiple consecutive switchHold holds (switchhold.go:11-52)
\*     with overlapping 5s switchTimeout timers capturing gen, proving stale
\*     timers never end a newer hold.
\*   - Part = "dropdown": MainWindow.updateProfiles (mainwindow.go:125-167,
\*     696-721) with updatingProfiles re-entrancy guard, UpdateStrings by-name
\*     dedup, selected-item by-name lookup, and metadata.Private masking.
EXTENDS Naturals, Sequences, FiniteSets

CONSTANTS
  Part,                    \* "backoff" | "hold" | "dropdown"
  MaxOps,
  \* Code facts for backoff (sources.go, files.go):
  RetryStopsAtMax,         \* src:124-129 retryDelay returns false when n > maxRetries (5)
  SuccessResetsFailures,   \* src:102, files:210 successful fetch resets failures = 0
  AwaitIgnoresNonMask,     \* src:137-148 await loops while got&mask == 0
  NoTaildropStopsPolling,  \* files:221-225 isNoTaildrop sets failures=0, pushes empty, leaves timer=nil
  \* Code facts for switchHold (switchhold.go, app.go):
  HoldChecksWantRunning,   \* hold:50-52 switching requires s.Prefs.WantRunning()
  HoldStartsOnce,          \* hold:21-24 start = h.held == nil; if start { h.gen++ }
  ExpireChecksGen,         \* hold:42-45 expire checks gen != h.gen
  ExpireClearsHeld,        \* hold:46 expire sets h.held = nil
  \* Code facts for ProfileDropDown (mainwindow.go):
  UpdatingGuardActive,     \* win:126-128, 697-698 updatingProfiles suppresses selected-item
  SkipsCurrentProfile,     \* win:151-153 if profile.ID == win.activeProfileID { return }
  LookupByProfileID,       \* win:141-144 FALSE on master (looks up by p.Name, not p.ID!)
  PrivateMatchesMaskedName \* win:706-717 FALSE on master (populates masked name, searches unmasked!)

MaxRetries == 5

\* Profile list scenarios for Part = "dropdown":
\* "AB_A": [A(alice), B(bob)] active=A
\* "AB_B": [A(alice), B(bob)] active=B
\* "DUP_A2": [A1(alice), A2(alice)] active=A2 (same name on two tailnets!)
DropConfigs == {"AB_A", "AB_B", "DUP_A2"}

VARIABLES
  \* -------- Part = "backoff" state --------
  bfMode,         \* "profiles" | "files"
  bfPhase,        \* "fetching" | "waiting"
  bfFailures,     \* Nat
  bfTimerArmed,   \* BOOLEAN: retry timer armed
  bfWaitCause,    \* "none" | "signal" | "refresh" | "retry"
  bfPushedEmpty,  \* BOOLEAN (for ErrNoTaildrop)
  bfBadFetch,     \* ghost: TRUE if fetch ran without mask signal, refresh, or retry
  bfOverRetry,    \* ghost: TRUE if retry timer armed past MaxRetries
  bfMissedRetry,  \* ghost: TRUE if failure <= MaxRetries failed to arm retry

  \* -------- Part = "hold" state --------
  hOnline,        \* App.online
  hHeld,          \* "none" | "NoState" | "Starting"
  hGen,           \* switchHold.gen
  hTimers,        \* set of armed timer gens (0..3)
  hSwitchingUI,   \* tray/window disabled by setSwitching
  hStartsInHold,  \* ghost: how many start=TRUE happened during current hold
  hStaleExpired,  \* ghost: TRUE if a timer from an older gen ended an active newer hold
  hBadHold,       \* ghost: TRUE if non-switching status was held (e.g. !WantRunning or !online)

  \* -------- Part = "dropdown" state --------
  dPrivate,       \* metadata.Private
  dCfg,           \* "none" | DropConfigs
  dRows,          \* Nat: number of distinct rows shown in GtkStringList
  dSelectedRow,   \* 0 (none) | 1 | 2
  dActiveID,      \* "" | "A" | "B" | "A1" | "A2"
  dSpuriousSw,    \* ghost: TRUE if updateProfiles triggered Profiles.Switch
  dBadSwitch,     \* ghost: TRUE if user pick switched to already-active or wrong profile
  dRowMismatch,   \* ghost: TRUE if row count != profile count
  dSelMismatch,   \* ghost: TRUE if active profile not selected after updateProfiles

  ops

vars == <<
  bfMode, bfPhase, bfFailures, bfTimerArmed, bfWaitCause, bfPushedEmpty,
  bfBadFetch, bfOverRetry, bfMissedRetry,
  hOnline, hHeld, hGen, hTimers, hSwitchingUI, hStartsInHold, hStaleExpired, hBadHold,
  dPrivate, dCfg, dRows, dSelectedRow, dActiveID, dSpuriousSw, dBadSwitch,
  dRowMismatch, dSelMismatch, ops
>>

Init ==
  /\ bfMode \in (IF Part = "backoff" THEN {"profiles", "files"} ELSE {"profiles"})
  /\ bfPhase = "fetching"
  /\ bfFailures = 0
  /\ bfTimerArmed = FALSE
  /\ bfWaitCause = "signal"
  /\ bfPushedEmpty = FALSE
  /\ bfBadFetch = FALSE
  /\ bfOverRetry = FALSE
  /\ bfMissedRetry = FALSE
  /\ hOnline = TRUE
  /\ hHeld = "none"
  /\ hGen = 0
  /\ hTimers = {}
  /\ hSwitchingUI = FALSE
  /\ hStartsInHold = 0
  /\ hStaleExpired = FALSE
  /\ hBadHold = FALSE
  /\ dPrivate \in (IF Part = "dropdown" THEN BOOLEAN ELSE {FALSE})
  /\ dCfg = "none"
  /\ dRows = 0
  /\ dSelectedRow = 0
  /\ dActiveID = ""
  /\ dSpuriousSw = FALSE
  /\ dBadSwitch = FALSE
  /\ dRowMismatch = FALSE
  /\ dSelMismatch = FALSE
  /\ ops = 0

\* ---------------- Part = "backoff" actions (sources.go, files.go) ----------------

\* Fetch succeeds: failures reset to 0, waits without retry timer (src:101-103, files:209-219).
BfFetchSucceeds ==
  /\ Part = "backoff"
  /\ bfPhase = "fetching"
  /\ ops < MaxOps
  /\ ops' = ops + 1
  /\ bfPhase' = "waiting"
  /\ bfFailures' = IF SuccessResetsFailures THEN 0 ELSE bfFailures
  /\ bfTimerArmed' = FALSE
  /\ bfWaitCause' = "none"
  /\ bfPushedEmpty' = FALSE
  /\ UNCHANGED <<bfMode, bfBadFetch, bfOverRetry, bfMissedRetry,
                 hOnline, hHeld, hGen, hTimers, hSwitchingUI, hStartsInHold, hStaleExpired, hBadHold,
                 dPrivate, dCfg, dRows, dSelectedRow, dActiveID, dSpuriousSw, dBadSwitch,
                 dRowMismatch, dSelMismatch>>

\* Fetch fails with transient/lasting error (src:91-100, files:227-236).
BfFetchFails ==
  /\ Part = "backoff"
  /\ bfPhase = "fetching"
  /\ ops < MaxOps
  /\ ops' = ops + 1
  /\ LET n == bfFailures + 1
         arm == IF RetryStopsAtMax THEN (n >= 1 /\ n <= MaxRetries) ELSE TRUE
     IN
     /\ bfPhase' = "waiting"
     /\ bfFailures' = n
     /\ bfTimerArmed' = arm
     /\ bfWaitCause' = "none"
     /\ bfPushedEmpty' = FALSE
     /\ bfOverRetry' = (bfOverRetry \/ (arm /\ n > MaxRetries))
     /\ bfMissedRetry' = (bfMissedRetry \/ (~arm /\ n <= MaxRetries))
  /\ UNCHANGED <<bfMode, bfBadFetch,
                 hOnline, hHeld, hGen, hTimers, hSwitchingUI, hStartsInHold, hStaleExpired, hBadHold,
                 dPrivate, dCfg, dRows, dSelectedRow, dActiveID, dSpuriousSw, dBadSwitch,
                 dRowMismatch, dSelMismatch>>

\* Files fetch gets ErrNoTaildrop: failures=0, push empty, no timer (files:221-225).
BfNoTaildrop ==
  /\ Part = "backoff"
  /\ bfMode = "files"
  /\ bfPhase = "fetching"
  /\ ops < MaxOps
  /\ ops' = ops + 1
  /\ bfPhase' = "waiting"
  /\ bfFailures' = 0
  /\ bfPushedEmpty' = TRUE
  /\ bfTimerArmed' = ~NoTaildropStopsPolling
  /\ bfWaitCause' = "none"
  /\ UNCHANGED <<bfMode, bfBadFetch, bfOverRetry, bfMissedRetry,
                 hOnline, hHeld, hGen, hTimers, hSwitchingUI, hStartsInHold, hStaleExpired, hBadHold,
                 dPrivate, dCfg, dRows, dSelectedRow, dActiveID, dSpuriousSw, dBadSwitch,
                 dRowMismatch, dSelMismatch>>

\* Backoff retry timer fires (src:143-144, files:313-314).
BfRetryFires ==
  /\ Part = "backoff"
  /\ bfPhase = "waiting"
  /\ bfTimerArmed
  /\ bfPhase' = "fetching"
  /\ bfTimerArmed' = FALSE
  /\ bfWaitCause' = "retry"
  /\ UNCHANGED <<bfMode, bfFailures, bfPushedEmpty, bfBadFetch, bfOverRetry, bfMissedRetry,
                 hOnline, hHeld, hGen, hTimers, hSwitchingUI, hStartsInHold, hStaleExpired, hBadHold,
                 dPrivate, dCfg, dRows, dSelectedRow, dActiveID, dSpuriousSw, dBadSwitch,
                 dRowMismatch, dSelMismatch, ops>>

\* Bus signal (in-mask or non-mask) or Refresh wakes await (src:135-149).
BfSignalOrRefresh ==
  /\ Part = "backoff"
  /\ bfPhase = "waiting"
  /\ ops < MaxOps
  /\ ops' = ops + 1
  /\ \/ \* Mask signal or Refresh -> triggers fetch (and resets Files failures on reset)
        /\ bfPhase' = "fetching"
        /\ bfTimerArmed' = FALSE
        /\ bfWaitCause' = "signal"
        /\ bfFailures' = IF bfMode = "files" THEN 0 ELSE bfFailures
        /\ UNCHANGED bfBadFetch
     \/ \* Non-mask signal (e.g. changePublished / engine): ignored if AwaitIgnoresNonMask
        /\ IF AwaitIgnoresNonMask
           THEN UNCHANGED <<bfPhase, bfTimerArmed, bfWaitCause, bfFailures, bfBadFetch>>
           ELSE /\ bfPhase' = "fetching"
                /\ bfTimerArmed' = FALSE
                /\ bfWaitCause' = "none"
                /\ bfBadFetch' = TRUE
                /\ UNCHANGED bfFailures
  /\ UNCHANGED <<bfMode, bfPushedEmpty, bfOverRetry, bfMissedRetry,
                 hOnline, hHeld, hGen, hTimers, hSwitchingUI, hStartsInHold, hStaleExpired, hBadHold,
                 dPrivate, dCfg, dRows, dSelectedRow, dActiveID, dSpuriousSw, dBadSwitch,
                 dRowMismatch, dSelMismatch>>

\* ---------------- Part = "hold" actions (switchhold.go, app.go:126-146) ----------------

\* An IPNStatus arrives and is offered to switchHold.offer(hOnline, s).
HoldOffer ==
  /\ Part = "hold"
  /\ ops < MaxOps
  /\ \E st \in {"NoState", "Starting", "Running", "Stopped"}, wantRun \in BOOLEAN :
       /\ ops' = ops + 1
       /\ LET isSw == (st \in {"NoState", "Starting"}) /\ (wantRun \/ ~HoldChecksWantRunning)
              shouldHold == hOnline /\ isSw
              trueSw == (st \in {"NoState", "Starting"}) /\ wantRun
          IN
          IF shouldHold
          THEN LET isStart == (hHeld = "none") \/ ~HoldStartsOnce
                   nextGen == IF isStart THEN hGen + 1 ELSE hGen
               IN
               /\ hHeld' = st
               /\ hGen' = nextGen
               /\ hTimers' = IF isStart THEN hTimers \cup {nextGen} ELSE hTimers
               /\ hSwitchingUI' = IF isStart THEN TRUE ELSE hSwitchingUI
               /\ hStartsInHold' = IF hHeld = "none" THEN 1 ELSE hStartsInHold + (IF isStart THEN 1 ELSE 0)
               /\ hBadHold' = (hBadHold \/ ~trueSw)
               /\ UNCHANGED hOnline
          ELSE /\ hHeld' = "none"
               /\ hGen' = hGen + 1
               /\ hOnline' = (st = "Running")
               /\ hSwitchingUI' = FALSE
               /\ hStartsInHold' = 0
               /\ UNCHANGED <<hTimers, hBadHold>>
  /\ UNCHANGED <<bfMode, bfPhase, bfFailures, bfTimerArmed, bfWaitCause, bfPushedEmpty,
                 bfBadFetch, bfOverRetry, bfMissedRetry, hStaleExpired,
                 dPrivate, dCfg, dRows, dSelectedRow, dActiveID, dSpuriousSw, dBadSwitch,
                 dRowMismatch, dSelMismatch>>

\* A previously armed switchTimeout(g) fires (app:133-138, hold:41-48).
HoldTimerFires ==
  /\ Part = "hold"
  /\ hTimers # {}
  /\ \E g \in hTimers :
       /\ hTimers' = hTimers \ {g}
       /\ IF hHeld # "none" /\ (g = hGen \/ ~ExpireChecksGen)
          THEN /\ hStaleExpired' = (hStaleExpired \/ (g # hGen))
               /\ hHeld' = IF ExpireClearsHeld THEN "none" ELSE hHeld
               /\ hOnline' = FALSE \* held status is NoState/Starting -> offline
               /\ hSwitchingUI' = FALSE
               /\ hStartsInHold' = 0
          ELSE UNCHANGED <<hHeld, hOnline, hSwitchingUI, hStartsInHold, hStaleExpired>>
  /\ UNCHANGED <<bfMode, bfPhase, bfFailures, bfTimerArmed, bfWaitCause, bfPushedEmpty,
                 bfBadFetch, bfOverRetry, bfMissedRetry, hGen, hBadHold,
                 dPrivate, dCfg, dRows, dSelectedRow, dActiveID, dSpuriousSw, dBadSwitch,
                 dRowMismatch, dSelMismatch, ops>>

\* ---------------- Part = "dropdown" actions (mainwindow.go:125-167, 696-721) ----------------

\* MainWindow.updateProfiles(cfg) (win:696-721).
DropUpdateProfiles ==
  /\ Part = "dropdown"
  /\ ops < MaxOps
  /\ \E cfg \in DropConfigs :
       /\ ops' = ops + 1
       /\ dCfg' = cfg
       /\ LET actID == CASE cfg = "AB_A" -> "A" [] cfg = "AB_B" -> "B" [] cfg = "DUP_A2" -> "A2"
              \* UpdateStrings deduplicates by displayed string when not keyed by ProfileID!
              rows == IF ~LookupByProfileID /\ (dPrivate \/ cfg = "DUP_A2") THEN 1 ELSE 2
              \* win:715-720: searches profileSortModel for status.Profile.Name
              \* When dPrivate is TRUE, rows contain "profile@example.com" while lookup checks real name!
              sel == IF dPrivate /\ ~PrivateMatchesMaskedName THEN 0
                     ELSE IF cfg = "AB_A" THEN 1
                     ELSE IF cfg = "AB_B" THEN (IF rows = 2 THEN 2 ELSE 1)
                     ELSE IF LookupByProfileID THEN 2 ELSE 1
          IN
          /\ dActiveID' = actID
          /\ dRows' = rows
          /\ dSelectedRow' = sel
          /\ dSpuriousSw' = (dSpuriousSw \/ ~UpdatingGuardActive)
          /\ dRowMismatch' = (dRowMismatch \/ (rows # 2))
          /\ dSelMismatch' = (dSelMismatch \/ (sel = 0))
  /\ UNCHANGED <<bfMode, bfPhase, bfFailures, bfTimerArmed, bfWaitCause, bfPushedEmpty,
                 bfBadFetch, bfOverRetry, bfMissedRetry,
                 hOnline, hHeld, hGen, hTimers, hSwitchingUI, hStartsInHold, hStaleExpired, hBadHold,
                 dPrivate, dBadSwitch>>

\* User picks a row in ProfileDropDown (win:125-167).
DropUserPicks ==
  /\ Part = "dropdown"
  /\ dCfg # "none"
  /\ dRows > 0
  /\ ops < MaxOps
  /\ \E row \in 1..dRows :
       /\ row # dSelectedRow
       /\ ops' = ops + 1
       /\ dSelectedRow' = row
       /\ LET pickedID == IF dCfg = "DUP_A2" THEN (IF LookupByProfileID /\ row = 2 THEN "A2" ELSE "A1")
                          ELSE IF row = 1 THEN "A" ELSE "B"
              callsSwitch == IF SkipsCurrentProfile THEN (pickedID # dActiveID) ELSE TRUE
              wrongSwitch == (callsSwitch /\ pickedID = dActiveID)
          IN
          dBadSwitch' = (dBadSwitch \/ wrongSwitch)
  /\ UNCHANGED <<bfMode, bfPhase, bfFailures, bfTimerArmed, bfWaitCause, bfPushedEmpty,
                 bfBadFetch, bfOverRetry, bfMissedRetry,
                 hOnline, hHeld, hGen, hTimers, hSwitchingUI, hStartsInHold, hStaleExpired, hBadHold,
                 dPrivate, dCfg, dRows, dActiveID, dSpuriousSw, dRowMismatch, dSelMismatch>>

Next ==
  \/ BfFetchSucceeds \/ BfFetchFails \/ BfNoTaildrop \/ BfRetryFires \/ BfSignalOrRefresh
  \/ HoldOffer \/ HoldTimerFires
  \/ DropUpdateProfiles \/ DropUserPicks

Spec == Init /\ [][Next]_vars

\* ---------------- Properties ----------------

TypeOK ==
  /\ bfPhase \in {"fetching", "waiting"}
  /\ hHeld \in {"none", "NoState", "Starting"}
  /\ dCfg \in {"none"} \cup DropConfigs

\* Backoff properties:
BackoffStops == ~bfOverRetry /\ ~bfMissedRetry
NoFetchWithoutCause == ~bfBadFetch
NoTaildropWaits == (bfPushedEmpty /\ bfPhase = "waiting") => ~bfTimerArmed

\* Multi-hold switchHold properties:
HoldOnlySwitching == ~hBadHold
StartOncePerHold == hStartsInHold <= 1
StaleTimerIgnored == ~hStaleExpired
ActiveMatchesHold == (hHeld # "none") <=> hSwitchingUI

\* ProfileDropDown properties:
ListNeverSwitches == ~dSpuriousSw
PickNeverSwitchesToCurrent == ~dBadSwitch
EachProfileListed == ~dRowMismatch
CurrentProfileSelected == ~dSelMismatch
=============================================================================
