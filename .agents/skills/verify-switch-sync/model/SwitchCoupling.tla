--------------------------- MODULE SwitchCoupling ---------------------------
\* Companion model to SwitchSync.tla closing its two documented gaps:
\*   1. Two coupled preference switches at once: a peer/Mullvad page's exit
\*      node switch (swE) and SelfPage's AdvertiseExitNode switch (swA).
\*      Turning swE on disables AdvertiseExitNode first (peerpage.go:183-196,
\*      mullvadpage.go:468-481); turning swA on calls DisableExitNode first
\*      (selfpage.go:146-155). Both share one daemon and one Bus.Run.
\*   2. Bus.SetRunning hold pausing publishing while switches are toggled and
\*      publishing the coalesced pending status once the hold releases.
EXTENDS Naturals

CONSTANTS
  MaxOps,
  \* Code facts shared with SwitchSync.tla plus coupling/hold facts:
  HandlerClearsSynced,      \* peer/self/mullvad handlers clear synced = false
  FailureFlipsBack,         \* handlers call sw.SetActive(!s) on error
  SetStateFirst,            \* cachedSwitch.set calls SetState before SetActive
  SetSkipsOnlySynced,       \* cachedSwitch.set skips only when c.synced && c.val == v
  PeerDisablesAdvertise,    \* peerpage.go:183-189 & mullvadpage.go:468-474 disable advertise on s=true
  AdvertiseDisablesExit,    \* selfpage.go:147-153 calls DisableExitNode on s=true
  HoldFlushesPending        \* bus.go:116-118 Bus.Run publishes pending when holds == 0

VARIABLES
  \* Daemon prefs (mutually exclusive when both steps succeed)
  dExit,        \* BOOLEAN: exit node active
  dAdv,         \* BOOLEAN: advertising exit node
  \* Bus state
  busHeld,      \* BOOLEAN: Bus.SetRunning hold active
  hasPending,   \* BOOLEAN: pending status waiting in Bus.Run
  pExit, pAdv,  \* pending status values
  hasQueued,    \* BOOLEAN: IdleAdd(a.update) queued on main loop
  qExit, qAdv,  \* queued status values
  \* Switch widgets (active, state, cached val, synced)
  eAct, eSt, eVal, eSync,
  aAct, aSt, aVal, aSync,
  spurious,     \* ghost: TRUE if status update triggered a LocalAPI call
  ops

vars == <<
  dExit, dAdv, busHeld, hasPending, pExit, pAdv, hasQueued, qExit, qAdv,
  eAct, eSt, eVal, eSync, aAct, aSt, aVal, aSync, spurious, ops
>>

Init ==
  /\ dExit = FALSE /\ dAdv = FALSE
  /\ busHeld = FALSE
  /\ hasPending = FALSE /\ pExit = FALSE /\ pAdv = FALSE
  /\ hasQueued = FALSE /\ qExit = FALSE /\ qAdv = FALSE
  /\ eAct = FALSE /\ eSt = FALSE /\ eVal = FALSE /\ eSync = TRUE
  /\ aAct = FALSE /\ aSt = FALSE /\ aVal = FALSE /\ aSync = TRUE
  /\ spurious = FALSE
  /\ ops = 0

\* User toggles Peer/Mullvad exit node switch to !eAct.
\* Step 1 (if turning on): AdvertiseExitNode(false).
\* Step 2: ExitNode(peer) or DisableExitNode(). Step 2 may fail (partial effect if step 1 ran!).
ToggleExitSwitch ==
  /\ ops < MaxOps
  /\ \E failStep2 \in BOOLEAN :
       LET s == ~eAct
           nextAdv  == IF s /\ PeerDisablesAdvertise THEN FALSE ELSE dAdv
           nextExit == IF failStep2 THEN dExit ELSE s
           changed  == (nextAdv # dAdv) \/ (nextExit # dExit)
       IN
       /\ ops' = ops + 1
       /\ dAdv' = nextAdv
       /\ dExit' = nextExit
       /\ eSync' = IF HandlerClearsSynced THEN FALSE ELSE eSync
       /\ eAct' = IF failStep2 /\ FailureFlipsBack THEN ~s ELSE s
       /\ eSt' = eSt \* handler returns true -> GTK keeps eSt until status update
       /\ IF changed
          THEN /\ hasPending' = TRUE /\ pExit' = nextExit /\ pAdv' = nextAdv
          ELSE UNCHANGED <<hasPending, pExit, pAdv>>
  /\ UNCHANGED <<busHeld, hasQueued, qExit, qAdv, eVal, aAct, aSt, aVal, aSync, spurious>>

\* User toggles SelfPage AdvertiseExitNode switch to !aAct.
\* Step 1 (if turning on): DisableExitNode().
\* Step 2: AdvertiseExitNode(s). Step 2 may fail.
ToggleAdvertiseSwitch ==
  /\ ops < MaxOps
  /\ \E failStep2 \in BOOLEAN :
       LET s == ~aAct
           nextExit == IF s /\ AdvertiseDisablesExit THEN FALSE ELSE dExit
           nextAdv  == IF failStep2 THEN dAdv ELSE s
           changed  == (nextExit # dExit) \/ (nextAdv # dAdv)
       IN
       /\ ops' = ops + 1
       /\ dExit' = nextExit
       /\ dAdv' = nextAdv
       /\ aSync' = IF HandlerClearsSynced THEN FALSE ELSE aSync
       /\ aAct' = IF failStep2 /\ FailureFlipsBack THEN ~s ELSE s
       /\ aSt' = aSt
       /\ IF changed
          THEN /\ hasPending' = TRUE /\ pExit' = nextExit /\ pAdv' = nextAdv
          ELSE UNCHANGED <<hasPending, pExit, pAdv>>
  /\ UNCHANGED <<busHeld, hasQueued, qExit, qAdv, eAct, eSt, eVal, eSync, aVal, spurious>>

\* Bus.SetRunning acquires or releases a publishing hold.
ToggleHold ==
  /\ ops < MaxOps
  /\ ops' = ops + 1
  /\ busHeld' = ~busHeld
  /\ IF busHeld /\ ~HoldFlushesPending
     THEN hasPending' = FALSE
     ELSE UNCHANGED hasPending
  /\ UNCHANGED <<dExit, dAdv, pExit, pAdv, hasQueued, qExit, qAdv,
                 eAct, eSt, eVal, eSync, aAct, aSt, aVal, aSync, spurious>>

\* Bus.Run publishes pending when !busHeld (overwriting/enqueueing latest for main loop).
BusPublish ==
  /\ ~busHeld
  /\ hasPending
  /\ hasPending' = FALSE
  /\ hasQueued' = TRUE
  /\ qExit' = pExit
  /\ qAdv' = pAdv
  /\ UNCHANGED <<dExit, dAdv, busHeld, pExit, pAdv,
                 eAct, eSt, eVal, eSync, aAct, aSt, aVal, aSync, spurious, ops>>

\* Main thread runs UpdateIPN for both SelfPage and PeerPage (cachedSwitch.set).
AppUpdate ==
  /\ hasQueued
  /\ hasQueued' = FALSE
  /\ LET eSkip == eSync /\ (eVal = qExit) /\ SetSkipsOnlySynced
         aSkip == aSync /\ (aVal = qAdv) /\ SetSkipsOnlySynced
         eSpur == ~eSkip /\ ~SetStateFirst /\ (eAct # qExit)
         aSpur == ~aSkip /\ ~SetStateFirst /\ (aAct # qAdv)
     IN
     /\ IF eSkip THEN UNCHANGED <<eAct, eSt, eVal, eSync>>
        ELSE /\ eAct' = qExit /\ eSt' = qExit /\ eVal' = qExit /\ eSync' = TRUE
     /\ IF aSkip THEN UNCHANGED <<aAct, aSt, aVal, aSync>>
        ELSE /\ aAct' = qAdv /\ aSt' = qAdv /\ aVal' = qAdv /\ aSync' = TRUE
     /\ spurious' = (spurious \/ eSpur \/ aSpur)
  /\ UNCHANGED <<dExit, dAdv, busHeld, hasPending, pExit, pAdv, qExit, qAdv, ops>>

Next ==
  \/ ToggleExitSwitch
  \/ ToggleAdvertiseSwitch
  \/ ToggleHold
  \/ BusPublish
  \/ AppUpdate

Spec == Init /\ [][Next]_vars

TypeOK ==
  /\ dExit \in BOOLEAN /\ dAdv \in BOOLEAN /\ busHeld \in BOOLEAN
  /\ eAct \in BOOLEAN /\ eSt \in BOOLEAN /\ aAct \in BOOLEAN /\ aSt \in BOOLEAN

\* When settled (no hold, no pending notify, no queued update), both switches
\* match tailscaled's actual ExitNode and AdvertiseExitNode prefs.
CoupledSwitchesMatchPrefs ==
  (~busHeld /\ ~hasPending /\ ~hasQueued) =>
    /\ eAct = dExit /\ eSt = dExit
    /\ aAct = dAdv  /\ aSt = dAdv

\* Never both using an exit node and advertising one simultaneously.
ExitAndAdvertiseMutuallyExclusive == ~(dExit /\ dAdv)

\* Applying status updates to either switch never calls the LocalAPI.
NoCoupledCallFromUpdate == ~spurious
=============================================================================
