------------------------------ MODULE Tray ------------------------------
\* System tray lifecycle (tray-icon GSetting, initTray/startTray/Close/Quit,
\* D-Bus Start failures), dirty-diff cache (icon + menu items), SetSwitching
\* hold & replay, Switch account submenu diffing (syncAccounts /
\* rebuildAccountMenu / clearAccountMenu / SetActiveProfile), and D-Bus menu
\* click callbacks.
\*
\* Trayscale paths: tray = internal/tray/tray.go, prof = internal/tray/profile.go,
\* app = internal/ui/app.go, set = internal/ui/settings.go.
\*
\* Each App main-thread call and each D-Bus click callback is one atomic step.
\* Code-fact constants are read from the Go source by scripts/check-tray.
EXTENDS Naturals, Sequences, FiniteSets

CONSTANTS
  MaxOps,
  MaxStartFails,
  \* Code facts read from the Go source:
  StartChecksExisting,      \* tray:87 Start returns early if t.item != nil
  CloseResetsSwitching,     \* tray:137-160 Close resets t.switching = false (FALSE on master!)
  StatusIconChecksExit,     \* tray:254-262 statusIcon returns exit-node icon when ExitNodeActive
  ConnKeyIncludesSwitching, \* tray:230 connToggleHandle dirty key includes t.switching
  SwitchingReplaysLast,     \* tray:205-207 SetSwitching replays t.update(t.last) when last != nil
  SwitchingUpdatesAccount,  \* tray:202-204 SetSwitching updates accountItem enabled to !switching
  SyncRebuildsOnOrder,      \* tray:324 syncAccounts rebuilds when !slices.Equal(t.accountIDs, ids)
  SyncRenamesInPlace,       \* tray:328-335 syncAccounts updates profileItems[id] label in place
  ClearRemovesSubmenu,      \* tray:338-347 clearAccountMenu calls accountItem.Remove()
  RebuildMovesBeforeQuit,   \* tray:392-394 rebuildAccountMenu calls accountItem.MoveBefore(quitSep)
  ActiveUnchecksOld         \* tray:410-414 SetActiveProfile sets old item Off before new item On

\* Status kinds: "none" (no status yet), "stopped", "online", "exit", "no_addr"
StatusKinds == {"none", "stopped", "online", "exit", "no_addr"}

\* Profile list configs:
\* "none": nil, "A1": [A], "AB_A": [A,B] active=A, "AB_B": [A,B] active=B,
\* "AB_B2": [A,B'] active=A (B renamed), "BA_A": [B,A] active=A (reordered)
ProfileConfigs == {"none", "A1", "AB_A", "AB_B", "AB_B2", "BA_A"}

ProfileIDsOf(cfg) ==
  CASE cfg = "none"  -> <<>>
    [] cfg = "A1"    -> <<"A">>
    [] cfg = "AB_A"  -> <<"A", "B">>
    [] cfg = "AB_B"  -> <<"A", "B">>
    [] cfg = "AB_B2" -> <<"A", "B">>
    [] cfg = "BA_A"  -> <<"B", "A">>

ProfileNameOf(cfg, id) ==
  IF id = "A" THEN "alice"
  ELSE IF cfg = "AB_B2" THEN "bob__work"
  ELSE "bob"

ActiveOf(cfg) ==
  CASE cfg = "none"  -> ""
    [] cfg = "A1"    -> "A"
    [] cfg = "AB_A"  -> "A"
    [] cfg = "AB_B"  -> "B"
    [] cfg = "AB_B2" -> "A"
    [] cfg = "BA_A"  -> "A"

ExpectedIcon(st) ==
  IF st \in {"none", "stopped"} THEN "inactive"
  ELSE IF st = "exit" THEN "exit"
  ELSE "active"

ExpectedConnLabel(st) ==
  IF st \in {"online", "exit", "no_addr"} THEN "Disconnect" ELSE "Connect"

ExpectedExitLabel(st) ==
  IF st = "exit" THEN "Disable" ELSE "Enable"

ExpectedSelfLabel(st) ==
  IF st \in {"online", "exit"} THEN "self_addr" ELSE "Not connected"

ExpectedSelfConnected(st) == st \in {"online", "exit"}

VARIABLES
  \* App-level state
  settingOn,      \* GSetting tray-icon
  trayPtr,        \* BOOLEAN: a.tray != nil
  appIPN,         \* StatusKinds: a.ipn
  appProf,        \* ProfileConfigs: a.profileStatus
  appHold,        \* BOOLEAN: a.hold.active()

  \* Tray struct internal state (tray.go:65-82)
  itemCount,      \* Nat: number of live tray.Item instances registered on D-Bus (0, 1, or >1 if bug)
  tSwitching,     \* t.switching
  tLast,          \* StatusKinds: t.last ("none" when nil)
  tPrevIcon,      \* dirty cache for statusIconHandle
  tPrevConn,      \* dirty cache for connToggleHandle
  tPrevExit,      \* dirty cache for exitToggleHandle
  tPrevSelf,      \* dirty cache for selfHandle
  tAccountIDs,    \* Seq of IDs currently in t.accountIDs
  tActiveID,      \* t.activeID

  \* Observed D-Bus state (what a tray host reads from IconPixmap & GetLayout)
  dbusIcon,       \* "inactive" | "active" | "exit"
  dbusConnLabel,  \* "Connect" | "Disconnect"
  dbusConnEn,     \* BOOLEAN
  dbusExitLabel,  \* "Enable" | "Disable"
  dbusExitEn,     \* BOOLEAN
  dbusSelfLabel,  \* "Not connected" | "self_addr"
  dbusSelfEn,     \* BOOLEAN
  dbusHasAcct,    \* BOOLEAN: Switch account submenu present in menu
  dbusAcctAboveQ, \* BOOLEAN: Switch account placed above quitSep
  dbusAcctEn,     \* BOOLEAN: Switch account enabled
  dbusAcctIDs,    \* Seq of IDs visible in submenu
  dbusAcctLabels, \* [ {"A", "B"} -> STRING ] visible labels
  dbusAcctRadio,  \* SUBSET {"A", "B"} set of radio items currently checked On

  \* Ghost counters
  ops, startFails

vars == <<
  settingOn, trayPtr, appIPN, appProf, appHold,
  itemCount, tSwitching, tLast, tPrevIcon, tPrevConn, tPrevExit, tPrevSelf,
  tAccountIDs, tActiveID,
  dbusIcon, dbusConnLabel, dbusConnEn, dbusExitLabel, dbusExitEn,
  dbusSelfLabel, dbusSelfEn, dbusHasAcct, dbusAcctAboveQ, dbusAcctEn,
  dbusAcctIDs, dbusAcctLabels, dbusAcctRadio, ops, startFails
>>

Init ==
  /\ settingOn = TRUE
  /\ trayPtr = FALSE
  /\ appIPN = "none"
  /\ appProf = "none"
  /\ appHold = FALSE
  /\ itemCount = 0
  /\ tSwitching = FALSE
  /\ tLast = "none"
  /\ tPrevIcon = ""
  /\ tPrevConn = [lbl |-> "", sw |-> FALSE]
  /\ tPrevExit = [lbl |-> "", en |-> FALSE]
  /\ tPrevSelf = [lbl |-> "", en |-> FALSE]
  /\ tAccountIDs = <<>>
  /\ tActiveID = ""
  /\ dbusIcon = "inactive"
  /\ dbusConnLabel = "Connect"
  /\ dbusConnEn = TRUE
  /\ dbusExitLabel = "Enable"
  /\ dbusExitEn = FALSE
  /\ dbusSelfLabel = "Not connected"
  /\ dbusSelfEn = FALSE
  /\ dbusHasAcct = FALSE
  /\ dbusAcctAboveQ = TRUE
  /\ dbusAcctEn = TRUE
  /\ dbusAcctIDs = <<>>
  /\ dbusAcctLabels = [id \in {"A", "B"} |-> ""]
  /\ dbusAcctRadio = {}
  /\ ops = 0
  /\ startFails = 0

\* ---------------- Helpers matching tray.go ----------------

\* t.update(status) (tray:210-262) given current tSwitching and dirty caches.
ApplyUpdate(st, sw, pIcon, pConn, pExit, pSelf, dIcon, dCL, dCE, dEL, dEE, dSL, dSE) ==
  LET newIcon == IF StatusIconChecksExit THEN ExpectedIcon(st)
                 ELSE IF st \in {"none", "stopped"} THEN "inactive" ELSE "active"
      connLbl == ExpectedConnLabel(st)
      exitLbl == ExpectedExitLabel(st)
      selfLbl == ExpectedSelfLabel(st)
      en      == ExpectedSelfConnected(st) /\ ~sw
      iconDirty == pIcon # newIcon
      connKey   == IF ConnKeyIncludesSwitching THEN [lbl |-> connLbl, sw |-> sw]
                   ELSE [lbl |-> connLbl, sw |-> FALSE]
      connDirty == pConn # connKey
      exitDirty == pExit # [lbl |-> exitLbl, en |-> en]
      selfDirty == pSelf # [lbl |-> selfLbl, en |-> en]
  IN [
    pIcon |-> IF iconDirty THEN newIcon ELSE pIcon,
    pConn |-> IF connDirty THEN connKey ELSE pConn,
    pExit |-> IF exitDirty THEN [lbl |-> exitLbl, en |-> en] ELSE pExit,
    pSelf |-> IF selfDirty THEN [lbl |-> selfLbl, en |-> en] ELSE pSelf,
    dIcon |-> IF iconDirty THEN newIcon ELSE dIcon,
    dCL   |-> IF connDirty THEN connLbl ELSE dCL,
    dCE   |-> IF connDirty THEN ~sw ELSE dCE,
    dEL   |-> IF exitDirty THEN exitLbl ELSE dEL,
    dEE   |-> IF exitDirty THEN en ELSE dEE,
    dSL   |-> IF selfDirty THEN selfLbl ELSE dSL,
    dSE   |-> IF selfDirty THEN en ELSE dSE
  ]

\* t.syncAccounts(cfg) (tray:308-397)
SyncAccounts(cfg, sw, hasAcct, curIDs, curAboveQ, curEn, curLabels, curRadio, curActive) ==
  LET ids == ProfileIDsOf(cfg)
      act == ActiveOf(cfg)
  IN
  IF Len(ids) <= 1
  THEN [hasAcct |-> IF ClearRemovesSubmenu THEN FALSE ELSE hasAcct,
        ids |-> <<>>, aboveQ |-> TRUE, en |-> curEn,
        labels |-> [id \in {"A", "B"} |-> ""],
        radio |-> IF ClearRemovesSubmenu THEN {} ELSE curRadio,
        active |-> ""]
  ELSE IF ~hasAcct \/ (IF SyncRebuildsOnOrder THEN curIDs # ids ELSE Len(curIDs) # Len(ids))
  THEN [hasAcct |-> TRUE,
        ids |-> ids,
        aboveQ |-> RebuildMovesBeforeQuit,
        en |-> IF ~hasAcct THEN ~sw ELSE curEn,
        labels |-> [id \in {"A", "B"} |-> ProfileNameOf(cfg, id)],
        radio |-> IF act # "" THEN {act} ELSE {},
        active |-> act]
  ELSE [hasAcct |-> TRUE,
        ids |-> curIDs,
        aboveQ |-> curAboveQ,
        en |-> curEn,
        labels |-> IF SyncRenamesInPlace
                   THEN [id \in {"A", "B"} |-> ProfileNameOf(cfg, id)]
                   ELSE curLabels,
        radio |-> curRadio,
        active |-> curActive]

\* t.SetActiveProfile(id) (tray:399-415)
ApplyActiveProfile(id, hasAcct, curIDs, curRadio, curActive) ==
  IF ~hasAcct \/ id = "" \/ id = curActive \/ ~(\E i \in 1..Len(curIDs) : curIDs[i] = id)
  THEN [radio |-> curRadio, active |-> curActive]
  ELSE [radio |-> IF ActiveUnchecksOld THEN {id} ELSE curRadio \cup {id},
        active |-> id]

\* ---------------- Actions ----------------

\* App.initTray + App.startTray (app:653-775, set:38-40, 66-71).
StartTray ==
  /\ settingOn
  /\ ops < MaxOps
  /\ (~trayPtr \/ itemCount = 0 \/ ~StartChecksExisting)
  /\ ops' = ops + 1
  /\ \/ \* tray.New fails (D-Bus error): a.tray is allocated, itemCount stays 0
        /\ itemCount = 0
        /\ startFails < MaxStartFails
        /\ startFails' = startFails + 1
        /\ trayPtr' = TRUE
        /\ UNCHANGED <<settingOn, appIPN, appProf, appHold, itemCount, tSwitching, tLast,
                       tPrevIcon, tPrevConn, tPrevExit, tPrevSelf, tAccountIDs, tActiveID,
                       dbusIcon, dbusConnLabel, dbusConnEn, dbusExitLabel, dbusExitEn,
                       dbusSelfLabel, dbusSelfEn, dbusHasAcct, dbusAcctAboveQ, dbusAcctEn,
                       dbusAcctIDs, dbusAcctLabels, dbusAcctRadio>>
     \/ \* tray.New succeeds (tray:86-135), then startTray runs Update(appIPN) & SetSwitching(appHold)
        /\ LET freshTray == ~trayPtr
               sw0 == IF freshTray THEN FALSE ELSE tSwitching
               \* Start creates fresh menu with default props & calls syncAccounts(appProf)
               sa == SyncAccounts(appProf, sw0, FALSE, <<>>, TRUE, TRUE,
                                  [id \in {"A", "B"} |-> ""], {}, "")
               \* Start initializes prev to empty, menu to disconnected/Connect(enabled=TRUE)
               u1 == IF appIPN # "none"
                     THEN ApplyUpdate(appIPN, sw0, "", [lbl |-> "", sw |-> FALSE],
                                      [lbl |-> "", en |-> FALSE], [lbl |-> "", en |-> FALSE],
                                      "inactive", "Connect", TRUE, "Enable", FALSE, "Not connected", FALSE)
                     ELSE [pIcon |-> "", pConn |-> [lbl |-> "", sw |-> FALSE],
                           pExit |-> [lbl |-> "", en |-> FALSE], pSelf |-> [lbl |-> "", en |-> FALSE],
                           dIcon |-> "inactive", dCL |-> "Connect", dCE |-> TRUE,
                           dEL |-> "Enable", dEE |-> FALSE, dSL |-> "Not connected", dSE |-> FALSE]
               last1 == appIPN
               \* startTray then calls a.tray.SetSwitching(a.hold.active()) (app:774)
               swChanged == sw0 # appHold
               acctEn2 == IF swChanged /\ SwitchingUpdatesAccount /\ sa.hasAcct THEN ~appHold ELSE sa.en
               u2 == IF swChanged /\ SwitchingReplaysLast /\ last1 # "none"
                     THEN ApplyUpdate(last1, appHold, u1.pIcon, u1.pConn, u1.pExit, u1.pSelf,
                                      u1.dIcon, u1.dCL, u1.dCE, u1.dEL, u1.dEE, u1.dSL, u1.dSE)
                     ELSE u1
           IN
           /\ trayPtr' = TRUE
           /\ itemCount' = IF itemCount > 0 /\ StartChecksExisting THEN itemCount ELSE itemCount + 1
           /\ tSwitching' = appHold
           /\ tLast' = last1
           /\ tPrevIcon' = u2.pIcon
           /\ tPrevConn' = u2.pConn
           /\ tPrevExit' = u2.pExit
           /\ tPrevSelf' = u2.pSelf
           /\ tAccountIDs' = sa.ids
           /\ tActiveID' = sa.active
           /\ dbusIcon' = u2.dIcon
           /\ dbusConnLabel' = u2.dCL
           /\ dbusConnEn' = u2.dCE
           /\ dbusExitLabel' = u2.dEL
           /\ dbusExitEn' = u2.dEE
           /\ dbusSelfLabel' = u2.dSL
           /\ dbusSelfEn' = u2.dSE
           /\ dbusHasAcct' = sa.hasAcct
           /\ dbusAcctAboveQ' = sa.aboveQ
           /\ dbusAcctEn' = acctEn2
           /\ dbusAcctIDs' = sa.ids
           /\ dbusAcctLabels' = sa.labels
           /\ dbusAcctRadio' = sa.radio
        /\ UNCHANGED <<settingOn, appIPN, appProf, appHold, startFails>>

\* tray-icon GSetting toggles OFF -> a.tray.Close(); a.tray = nil (set:42-43).
TurnSettingOff ==
  /\ settingOn
  /\ ops < MaxOps
  /\ ops' = ops + 1
  /\ settingOn' = FALSE
  /\ trayPtr' = FALSE
  /\ itemCount' = 0
  /\ tSwitching' = IF CloseResetsSwitching THEN FALSE ELSE tSwitching
  /\ tLast' = "none"
  /\ tPrevIcon' = ""
  /\ tPrevConn' = [lbl |-> "", sw |-> FALSE]
  /\ tPrevExit' = [lbl |-> "", en |-> FALSE]
  /\ tPrevSelf' = [lbl |-> "", en |-> FALSE]
  /\ tAccountIDs' = <<>>
  /\ tActiveID' = ""
  /\ dbusHasAcct' = FALSE
  /\ dbusAcctIDs' = <<>>
  /\ dbusAcctRadio' = {}
  /\ UNCHANGED <<appIPN, appProf, appHold, dbusIcon, dbusConnLabel, dbusConnEn,
                 dbusExitLabel, dbusExitEn, dbusSelfLabel, dbusSelfEn,
                 dbusAcctAboveQ, dbusAcctEn, dbusAcctLabels, startFails>>

\* tray-icon GSetting toggles ON -> schedules initTray (set:38-40).
TurnSettingOn ==
  /\ ~settingOn
  /\ ops < MaxOps
  /\ ops' = ops + 1
  /\ settingOn' = TRUE
  /\ UNCHANGED <<trayPtr, appIPN, appProf, appHold, itemCount, tSwitching, tLast,
                 tPrevIcon, tPrevConn, tPrevExit, tPrevSelf, tAccountIDs, tActiveID,
                 dbusIcon, dbusConnLabel, dbusConnEn, dbusExitLabel, dbusExitEn,
                 dbusSelfLabel, dbusSelfEn, dbusHasAcct, dbusAcctAboveQ, dbusAcctEn,
                 dbusAcctIDs, dbusAcctLabels, dbusAcctRadio, startFails>>

\* App.showIPN calls a.tray.Update(status) (app:290, tray:162-176).
ReceiveIPN ==
  /\ ops < MaxOps
  /\ \E st \in StatusKinds \ {"none"} :
       /\ ops' = ops + 1
       /\ appIPN' = st
       /\ IF trayPtr /\ itemCount > 0
          THEN LET u == ApplyUpdate(st, tSwitching, tPrevIcon, tPrevConn, tPrevExit, tPrevSelf,
                                    dbusIcon, dbusConnLabel, dbusConnEn, dbusExitLabel, dbusExitEn,
                                    dbusSelfLabel, dbusSelfEn)
               IN
               /\ tLast' = st
               /\ tPrevIcon' = u.pIcon
               /\ tPrevConn' = u.pConn
               /\ tPrevExit' = u.pExit
               /\ tPrevSelf' = u.pSelf
               /\ dbusIcon' = u.dIcon
               /\ dbusConnLabel' = u.dCL
               /\ dbusConnEn' = u.dCE
               /\ dbusExitLabel' = u.dEL
               /\ dbusExitEn' = u.dEE
               /\ dbusSelfLabel' = u.dSL
               /\ dbusSelfEn' = u.dSE
          ELSE UNCHANGED <<tLast, tPrevIcon, tPrevConn, tPrevExit, tPrevSelf,
                           dbusIcon, dbusConnLabel, dbusConnEn, dbusExitLabel, dbusExitEn,
                           dbusSelfLabel, dbusSelfEn>>
  /\ UNCHANGED <<settingOn, trayPtr, appProf, appHold, itemCount, tSwitching,
                 tAccountIDs, tActiveID, dbusHasAcct, dbusAcctAboveQ, dbusAcctEn,
                 dbusAcctIDs, dbusAcctLabels, dbusAcctRadio, startFails>>

\* App.update ProfileStatus calls SetProfiles + SetActiveProfile (app:182-189).
ReceiveProfiles ==
  /\ ops < MaxOps
  /\ \E cfg \in ProfileConfigs \ {"none"} :
       /\ ops' = ops + 1
       /\ appProf' = cfg
       /\ IF trayPtr /\ itemCount > 0
          THEN LET sa == SyncAccounts(cfg, tSwitching, dbusHasAcct, tAccountIDs,
                                      dbusAcctAboveQ, dbusAcctEn, dbusAcctLabels,
                                      dbusAcctRadio, tActiveID)
                   ap == ApplyActiveProfile(ActiveOf(cfg), sa.hasAcct, sa.ids, sa.radio, sa.active)
               IN
               /\ tAccountIDs' = sa.ids
               /\ tActiveID' = ap.active
               /\ dbusHasAcct' = sa.hasAcct
               /\ dbusAcctAboveQ' = sa.aboveQ
               /\ dbusAcctEn' = sa.en
               /\ dbusAcctIDs' = sa.ids
               /\ dbusAcctLabels' = sa.labels
               /\ dbusAcctRadio' = ap.radio
          ELSE UNCHANGED <<tAccountIDs, tActiveID, dbusHasAcct, dbusAcctAboveQ,
                           dbusAcctEn, dbusAcctIDs, dbusAcctLabels, dbusAcctRadio>>
  /\ UNCHANGED <<settingOn, trayPtr, appIPN, appHold, itemCount, tSwitching, tLast,
                 tPrevIcon, tPrevConn, tPrevExit, tPrevSelf, dbusIcon, dbusConnLabel,
                 dbusConnEn, dbusExitLabel, dbusExitEn, dbusSelfLabel, dbusSelfEn, startFails>>

\* App.setSwitching(on) calls a.tray.SetSwitching(on) (app:204, tray:190-208).
\* switchHold only starts a hold while App.online is true (switchhold:20).
ToggleSwitching ==
  /\ ops < MaxOps
  /\ (~appHold => appIPN \in {"online", "exit", "no_addr"})
  /\ ops' = ops + 1
  /\ LET newHold == ~appHold IN
     /\ appHold' = newHold
     /\ IF ~trayPtr \/ tSwitching = newHold
        THEN UNCHANGED <<tSwitching, tPrevIcon, tPrevConn, tPrevExit, tPrevSelf,
                         dbusIcon, dbusConnLabel, dbusConnEn, dbusExitLabel, dbusExitEn,
                         dbusSelfLabel, dbusSelfEn, dbusAcctEn>>
        ELSE /\ tSwitching' = newHold
             /\ dbusAcctEn' = IF dbusHasAcct /\ SwitchingUpdatesAccount THEN ~newHold ELSE dbusAcctEn
             /\ IF itemCount > 0 /\ tLast # "none" /\ SwitchingReplaysLast
                THEN LET u == ApplyUpdate(tLast, newHold, tPrevIcon, tPrevConn, tPrevExit, tPrevSelf,
                                          dbusIcon, dbusConnLabel, dbusConnEn, dbusExitLabel, dbusExitEn,
                                          dbusSelfLabel, dbusSelfEn)
                     IN
                     /\ tPrevIcon' = u.pIcon
                     /\ tPrevConn' = u.pConn
                     /\ tPrevExit' = u.pExit
                     /\ tPrevSelf' = u.pSelf
                     /\ dbusIcon' = u.dIcon
                     /\ dbusConnLabel' = u.dCL
                     /\ dbusConnEn' = u.dCE
                     /\ dbusExitLabel' = u.dEL
                     /\ dbusExitEn' = u.dEE
                     /\ dbusSelfLabel' = u.dSL
                     /\ dbusSelfEn' = u.dSE
                ELSE UNCHANGED <<tPrevIcon, tPrevConn, tPrevExit, tPrevSelf,
                                 dbusIcon, dbusConnLabel, dbusConnEn, dbusExitLabel, dbusExitEn,
                                 dbusSelfLabel, dbusSelfEn>>
  /\ UNCHANGED <<settingOn, trayPtr, appIPN, appProf, itemCount, tLast,
                 tAccountIDs, tActiveID, dbusHasAcct, dbusAcctAboveQ,
                 dbusAcctIDs, dbusAcctLabels, dbusAcctRadio, startFails>>

Next ==
  \/ StartTray
  \/ TurnSettingOff
  \/ TurnSettingOn
  \/ ReceiveIPN
  \/ ReceiveProfiles
  \/ ToggleSwitching

Spec == Init /\ [][Next]_vars

\* ---------------- Properties ----------------

Live == itemCount > 0

TypeOK ==
  /\ settingOn \in BOOLEAN
  /\ trayPtr \in BOOLEAN
  /\ appIPN \in StatusKinds
  /\ appProf \in ProfileConfigs
  /\ appHold \in BOOLEAN
  /\ itemCount \in Nat

\* 1. At most one tray item exists while enabled, and zero while disabled.
OneItemWhileOn ==
  /\ (~settingOn => itemCount = 0)
  /\ itemCount <= 1

\* 2. While a tray item is live, its icon matches the latest IPNStatus.
IconMatchesStatus ==
  Live => dbusIcon = ExpectedIcon(appIPN)

\* 3. While live, menu labels and sensitivity match the latest status and hold.
ItemsMatchStatus ==
  Live =>
    /\ dbusConnLabel = ExpectedConnLabel(appIPN)
    /\ dbusConnEn = ~appHold
    /\ dbusExitLabel = ExpectedExitLabel(appIPN)
    /\ dbusExitEn = (ExpectedSelfConnected(appIPN) /\ ~appHold)
    /\ dbusSelfLabel = ExpectedSelfLabel(appIPN)
    /\ dbusSelfEn = (ExpectedSelfConnected(appIPN) /\ ~appHold)

\* 4. Switch account submenu appears iff >1 profile, in order, with escaped labels.
AccountMenuMatchesProfiles ==
  Live =>
    /\ dbusHasAcct = (Len(ProfileIDsOf(appProf)) > 1)
    /\ (dbusHasAcct =>
         /\ dbusAcctIDs = ProfileIDsOf(appProf)
         /\ \A i \in 1..Len(dbusAcctIDs) :
              dbusAcctLabels[dbusAcctIDs[i]] = ProfileNameOf(appProf, dbusAcctIDs[i]))

\* 5. Switch account submenu is placed above the Quit separator.
AccountMenuPlaced ==
  (Live /\ dbusHasAcct) => dbusAcctAboveQ

\* 6. Switch account submenu is disabled exactly while a switch hold is active.
AccountMenuDisabledWhileHeld ==
  (Live /\ dbusHasAcct) => dbusAcctEn = ~appHold

\* 7. Exactly the active profile's radio item is checked.
CurrentProfileChecked ==
  (Live /\ dbusHasAcct) => dbusAcctRadio = {ActiveOf(appProf)}
=============================================================================
