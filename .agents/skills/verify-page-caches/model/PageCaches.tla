---------------------------- MODULE PageCaches ----------------------------
\* Incremental update caches and Bind replay in SelfPage and PeerPage:
\*   - SelfPage: selfIPNCache (init, prefs, stackTitle, hostname, fqdn,
\*     exitNodeRowInit, exitNodeSubtitle, exitNodeActive), incomingFiles badge,
\*     Bind replay across MainWindow restacks (selfpage.go:38-47, 380-530).
\*   - PeerPage: peerIPNCache (init, sendFile, online, exitNodeOption, exitNode,
\*     stackTitle, hostname, fqdn, created, lastSeen), peerEngineCache (init,
\*     rxBytes, txBytes, lastHandshake), iconNames / iconName + IconTheme::changed,
\*     Bind replay across MainWindow restacks (peerpage.go:36-54, 217-415).
\*
\* Oracle: after every sequence of status updates, file updates, engine updates,
\* Bind calls (restacks), and icon-theme changes, the cached widget & stackPage
\* state of the long-lived page must equal what a freshly built page would show
\* for the same latest statuses and icon theme.
EXTENDS Integers

CONSTANTS
  Part,                    \* "self" or "peer"
  MaxOps,
  \* Code facts read from internal/ui/selfpage.go & peerpage.go:
  SelfBindReplaysTitle,    \* self:382-384 Bind replays c.stackTitle when ipn.init
  SelfBindReplaysBadge,    \* self:386 Bind calls applyIncomingBadge()
  SelfExitSubtitleChecked, \* self:517 updateExitNodeRow checks !exitNodeRowInit || exitNodeSubtitle != subtitle
  SelfExitActiveChecked,   \* self:524 updateExitNodeRow checks !exitNodeRowInit || exitNodeActive != activatable
  SelfSameSelfChecksInit,  \* self:410 sameSelf := c.init && self == page.peer
  SelfSamePrefsChecksInit, \* self:411 samePrefs := c.init && status.Prefs == c.prefs
  PeerSkipChecksAll,       \* peer:271 early return checks samePeer && sendFile && exitNode && exitSwitch.synced
  PeerBindReplaysTitle,    \* peer:219-221 Bind replays stackTitle & needsAttention when ipn.init
  PeerBindReplaysIcon,     \* peer:223-227 Bind replays iconName or calls updateIcon()
  PeerThemeUpdatesIcon,    \* app:314-323 IconTheme::changed calls page.updateIcon() on PeerPages
  PeerEngineChecksInit     \* peer:360-372 updateEngine checks !c.init || field != new

\* Simplified domain values for SelfPage & PeerPage truth
SelfNames == {"s1", "s2"}
ExitModes == {"none", "peer", "mullvad", "ip", "auto", "unavail"}
PeerNames == {"p1", "p2"}
Themes == {"adwaita", "breeze"}

\* Expected SelfPage exit-node row (subtitle, activatable) from ExitModes (self:498-530)
ExitSubtitleOf(m) == m
ExitActivatableOf(m) == m \in {"peer", "mullvad"}

\* Expected PeerPage icon key from (online, exitOpt, exitNode, theme) (peer:393-415)
IconGroupOf(on, opt, ex) ==
  IF ex THEN (IF ~on THEN "off_exit" ELSE "on_exit")
  ELSE IF ~on THEN "off_peer"
  ELSE IF opt THEN "exit_opt"
  ELSE "on_peer"

ResolvedIcon(grp, th) ==
  IF grp \in {"exit_opt", "on_peer"} THEN <<grp, th>> ELSE <<grp, "common">>

VARIABLES
  \* -------- SelfPage truth & page state --------
  sName, sPrefs, sExit, sFiles, \* latest status truth
  sBound,                       \* BOOLEAN: stackPage != nil (has been Bind'd at least once)
  scInit, scPeerName, scPrefs, scStackTitle, scHost,
  scExitInit, scExitSub, scExitAct,
  swTitle, swRoutes, swExitSub, swExitAct, swStackTitle, swStackBadge,

  \* -------- PeerPage truth & page state --------
  pName, pOnline, pExitOpt, pExitNode, pSendFile, pRx, pTheme, \* latest truth
  pBound,
  pcInit, pcPeerVer, pcSendFile, pcOnline, pcExitOpt, pcExitNode, pcStackTitle, pcHost,
  peInit, peRx,
  pIconGroup, pIconName,
  pwHost, pwSendFile, pwOnline, pwExitOpt, pwExitNode, pwRx,
  pwStackTitle, pwStackAttn, pwStackIcon,

  ops

vars == <<
  sName, sPrefs, sExit, sFiles, sBound,
  scInit, scPeerName, scPrefs, scStackTitle, scHost,
  scExitInit, scExitSub, scExitAct,
  swTitle, swRoutes, swExitSub, swExitAct, swStackTitle, swStackBadge,
  pName, pOnline, pExitOpt, pExitNode, pSendFile, pRx, pTheme, pBound,
  pcInit, pcPeerVer, pcSendFile, pcOnline, pcExitOpt, pcExitNode, pcStackTitle, pcHost,
  peInit, peRx, pIconGroup, pIconName,
  pwHost, pwSendFile, pwOnline, pwExitOpt, pwExitNode, pwRx,
  pwStackTitle, pwStackAttn, pwStackIcon, ops
>>

Init ==
  /\ sName = "s1" /\ sPrefs = 0 /\ sExit = "none" /\ sFiles = 0
  /\ sBound = FALSE
  /\ scInit = FALSE /\ scPeerName = "s1" /\ scPrefs = 0 /\ scStackTitle = "" /\ scHost = ""
  /\ scExitInit = FALSE /\ scExitSub = "" /\ scExitAct = FALSE
  /\ swTitle = "" /\ swRoutes = -1 /\ swExitSub = "" /\ swExitAct = FALSE
  /\ swStackTitle = "" /\ swStackBadge = 0
  /\ pName = "p1" /\ pOnline = TRUE /\ pExitOpt = FALSE /\ pExitNode = FALSE /\ pSendFile = FALSE
  /\ pRx = 0 /\ pTheme = "adwaita"
  /\ pBound = FALSE
  /\ pcInit = FALSE /\ pcPeerVer = [name |-> "p1", online |-> TRUE, opt |-> FALSE]
  /\ pcSendFile = FALSE /\ pcOnline = FALSE /\ pcExitOpt = FALSE /\ pcExitNode = FALSE
  /\ pcStackTitle = "" /\ pcHost = ""
  /\ peInit = FALSE /\ peRx = -1
  /\ pIconGroup = "none" /\ pIconName = <<"none", "common">>
  /\ pwHost = "" /\ pwSendFile = FALSE /\ pwOnline = FALSE /\ pwExitOpt = FALSE
  /\ pwExitNode = FALSE /\ pwRx = -1
  /\ pwStackTitle = "" /\ pwStackAttn = FALSE /\ pwStackIcon = <<"none", "common">>
  /\ ops = 0

\* ---------------- SelfPage actions (selfpage.go) ----------------

SelfUpdateIPN ==
  /\ Part = "self"
  /\ ops < MaxOps
  /\ \E nm \in SelfNames, pr \in {0, 1}, ex \in ExitModes :
       /\ ops' = ops + 1
       /\ sName' = nm /\ sPrefs' = pr /\ sExit' = ex
       /\ LET sameSelf == (IF SelfSameSelfChecksInit THEN scInit ELSE TRUE) /\ (nm = scPeerName)
              samePrefs == (IF SelfSamePrefsChecksInit THEN scInit ELSE TRUE) /\ (pr = scPrefs)
              sub == ExitSubtitleOf(ex)
              act == ExitActivatableOf(ex)
              updSub == ~scExitInit \/ (SelfExitSubtitleChecked /\ scExitSub # sub)
              updAct == ~scExitInit \/ (SelfExitActiveChecked /\ scExitAct # act)
              updTitle == ~sameSelf /\ (~scInit \/ scStackTitle # nm)
              updHost  == ~sameSelf /\ (~scInit \/ scHost # nm)
          IN
          /\ scPeerName' = nm
          /\ scInit' = TRUE
          /\ scExitInit' = TRUE
          /\ scExitSub' = IF updSub THEN sub ELSE scExitSub
          /\ swExitSub' = IF updSub THEN sub ELSE swExitSub
          /\ scExitAct' = IF updAct THEN act ELSE scExitAct
          /\ swExitAct' = IF updAct THEN act ELSE swExitAct
          /\ scStackTitle' = IF updTitle THEN nm ELSE scStackTitle
          /\ swStackTitle' = IF updTitle /\ sBound THEN nm ELSE swStackTitle
          /\ scHost' = IF updHost THEN nm ELSE scHost
          /\ swTitle' = IF updHost THEN nm ELSE swTitle
          /\ scPrefs' = IF ~samePrefs THEN pr ELSE scPrefs
          /\ swRoutes' = IF ~samePrefs THEN pr ELSE swRoutes
  /\ UNCHANGED <<sFiles, sBound, swStackBadge,
                 pName, pOnline, pExitOpt, pExitNode, pSendFile, pRx, pTheme, pBound,
                 pcInit, pcPeerVer, pcSendFile, pcOnline, pcExitOpt, pcExitNode, pcStackTitle, pcHost,
                 peInit, peRx, pIconGroup, pIconName,
                 pwHost, pwSendFile, pwOnline, pwExitOpt, pwExitNode, pwRx,
                 pwStackTitle, pwStackAttn, pwStackIcon>>

SelfUpdateFiles ==
  /\ Part = "self"
  /\ ops < MaxOps
  /\ \E nf \in {0, 1, 2} \ {sFiles} :
       /\ ops' = ops + 1
       /\ sFiles' = nf
       /\ swStackBadge' = IF sBound THEN nf ELSE swStackBadge
  /\ UNCHANGED <<sName, sPrefs, sExit, sBound,
                 scInit, scPeerName, scPrefs, scStackTitle, scHost,
                 scExitInit, scExitSub, scExitAct, swTitle, swRoutes, swExitSub, swExitAct, swStackTitle,
                 pName, pOnline, pExitOpt, pExitNode, pSendFile, pRx, pTheme, pBound,
                 pcInit, pcPeerVer, pcSendFile, pcOnline, pcExitOpt, pcExitNode, pcStackTitle, pcHost,
                 peInit, peRx, pIconGroup, pIconName,
                 pwHost, pwSendFile, pwOnline, pwExitOpt, pwExitNode, pwRx,
                 pwStackTitle, pwStackAttn, pwStackIcon>>

\* MainWindow adds or restacks SelfPage -> Bind(newStackPage) (self:380-387).
SelfBind ==
  /\ Part = "self"
  /\ ops < MaxOps
  /\ ops' = ops + 1
  /\ sBound' = TRUE
  /\ swStackTitle' = IF scInit /\ SelfBindReplaysTitle THEN scStackTitle ELSE ""
  /\ swStackBadge' = IF SelfBindReplaysBadge THEN sFiles ELSE 0
  /\ UNCHANGED <<sName, sPrefs, sExit, sFiles,
                 scInit, scPeerName, scPrefs, scStackTitle, scHost,
                 scExitInit, scExitSub, scExitAct, swTitle, swRoutes, swExitSub, swExitAct,
                 pName, pOnline, pExitOpt, pExitNode, pSendFile, pRx, pTheme, pBound,
                 pcInit, pcPeerVer, pcSendFile, pcOnline, pcExitOpt, pcExitNode, pcStackTitle, pcHost,
                 peInit, peRx, pIconGroup, pIconName,
                 pwHost, pwSendFile, pwOnline, pwExitOpt, pwExitNode, pwRx,
                 pwStackTitle, pwStackAttn, pwStackIcon>>

\* ---------------- PeerPage actions (peerpage.go) ----------------

PeerUpdateIPN ==
  /\ Part = "peer"
  /\ ops < MaxOps
  /\ \E nm \in PeerNames, on \in BOOLEAN, opt \in BOOLEAN, ex \in BOOLEAN, sf \in BOOLEAN :
       /\ ops' = ops + 1
       /\ pName' = nm /\ pOnline' = on /\ pExitOpt' = opt /\ pExitNode' = ex /\ pSendFile' = sf
       /\ LET newVer == [name |-> nm, online |-> on, opt |-> opt]
              samePeer == pcInit /\ newVer = pcPeerVer
              earlyRet == IF PeerSkipChecksAll
                          THEN samePeer /\ pcSendFile = sf /\ pcExitNode = ex
                          ELSE samePeer /\ pcExitNode = ex \* bug: ignores sendFile
          IN
          /\ pcPeerVer' = newVer
          /\ IF earlyRet
             THEN UNCHANGED <<pcInit, pcSendFile, pcOnline, pcExitOpt, pcExitNode, pcStackTitle, pcHost,
                              pIconGroup, pIconName, pwHost, pwSendFile, pwOnline, pwExitOpt, pwExitNode,
                              pwStackTitle, pwStackAttn, pwStackIcon>>
             ELSE LET effOn == IF samePeer THEN pcOnline ELSE on
                      effOpt == IF samePeer THEN pcExitOpt ELSE opt
                      grp == IconGroupOf(effOn, effOpt, ex)
                      iconCh == grp # pIconGroup
                      newIcon == IF iconCh THEN ResolvedIcon(grp, pTheme) ELSE pIconName
                      updSF == ~pcInit \/ pcSendFile # sf
                      updEx == ~pcInit \/ pcExitNode # ex
                      updTitle == ~samePeer /\ (~pcInit \/ pcStackTitle # nm)
                      updHost  == ~samePeer /\ (~pcInit \/ pcHost # nm)
                      updOpt   == ~samePeer /\ (~pcInit \/ pcExitOpt # effOpt)
                      updOn    == ~samePeer /\ (~pcInit \/ pcOnline # effOn)
                  IN
                  /\ pcInit' = TRUE
                  /\ pcSendFile' = IF updSF THEN sf ELSE pcSendFile
                  /\ pwSendFile' = IF updSF THEN sf ELSE pwSendFile
                  /\ pIconGroup' = grp
                  /\ pIconName' = newIcon
                  /\ pwStackIcon' = IF iconCh /\ pBound THEN newIcon ELSE pwStackIcon
                  /\ pcExitNode' = IF updEx THEN ex ELSE pcExitNode
                  /\ pwStackAttn' = IF updEx /\ pBound THEN ex ELSE pwStackAttn
                  /\ pwExitNode' = ex
                  /\ pcStackTitle' = IF updTitle THEN nm ELSE pcStackTitle
                  /\ pwStackTitle' = IF updTitle /\ pBound THEN nm ELSE pwStackTitle
                  /\ pcHost' = IF updHost THEN nm ELSE pcHost
                  /\ pwHost' = IF updHost THEN nm ELSE pwHost
                  /\ pcExitOpt' = IF updOpt THEN effOpt ELSE pcExitOpt
                  /\ pwExitOpt' = IF updOpt THEN effOpt ELSE pwExitOpt
                  /\ pcOnline' = IF updOn THEN effOn ELSE pcOnline
                  /\ pwOnline' = IF updOn THEN effOn ELSE pwOnline
  /\ UNCHANGED <<sName, sPrefs, sExit, sFiles, sBound,
                 scInit, scPeerName, scPrefs, scStackTitle, scHost,
                 scExitInit, scExitSub, scExitAct, swTitle, swRoutes, swExitSub, swExitAct, swStackTitle, swStackBadge,
                 pRx, pTheme, pBound, peInit, peRx, pwRx>>

PeerUpdateEngine ==
  /\ Part = "peer"
  /\ ops < MaxOps
  /\ \E rx \in {0, 100} :
       /\ ops' = ops + 1
       /\ pRx' = rx
       /\ LET upd == (IF PeerEngineChecksInit THEN ~peInit ELSE FALSE) \/ peRx # rx IN
          /\ peInit' = TRUE
          /\ peRx' = IF upd THEN rx ELSE peRx
          /\ pwRx' = IF upd THEN rx ELSE pwRx
  /\ UNCHANGED <<sName, sPrefs, sExit, sFiles, sBound,
                 scInit, scPeerName, scPrefs, scStackTitle, scHost,
                 scExitInit, scExitSub, scExitAct, swTitle, swRoutes, swExitSub, swExitAct, swStackTitle, swStackBadge,
                 pName, pOnline, pExitOpt, pExitNode, pSendFile, pTheme, pBound,
                 pcInit, pcPeerVer, pcSendFile, pcOnline, pcExitOpt, pcExitNode, pcStackTitle, pcHost,
                 pIconGroup, pIconName, pwHost, pwSendFile, pwOnline, pwExitOpt, pwExitNode,
                 pwStackTitle, pwStackAttn, pwStackIcon>>

\* MainWindow adds or restacks PeerPage -> Bind(newStackPage) (peer:217-228).
PeerBind ==
  /\ Part = "peer"
  /\ ops < MaxOps
  /\ ops' = ops + 1
  /\ pBound' = TRUE
  /\ pwStackTitle' = IF pcInit /\ PeerBindReplaysTitle THEN pcStackTitle ELSE ""
  /\ pwStackAttn' = IF pcInit /\ PeerBindReplaysTitle THEN pcExitNode ELSE FALSE
  /\ IF PeerBindReplaysIcon
     THEN IF pIconGroup # "none"
          THEN /\ pwStackIcon' = pIconName
               /\ UNCHANGED pIconName
          ELSE /\ pwStackIcon' = <<"none", "common">>
               /\ UNCHANGED pIconName
     ELSE /\ pwStackIcon' = <<"none", "common">>
          /\ UNCHANGED pIconName
  /\ UNCHANGED <<sName, sPrefs, sExit, sFiles, sBound,
                 scInit, scPeerName, scPrefs, scStackTitle, scHost,
                 scExitInit, scExitSub, scExitAct, swTitle, swRoutes, swExitSub, swExitAct, swStackTitle, swStackBadge,
                 pName, pOnline, pExitOpt, pExitNode, pSendFile, pRx, pTheme,
                 pcInit, pcPeerVer, pcSendFile, pcOnline, pcExitOpt, pcExitNode, pcStackTitle, pcHost,
                 peInit, peRx, pIconGroup, pwHost, pwSendFile, pwOnline, pwExitOpt, pwExitNode, pwRx>>

\* gtk.IconTheme::changed calls page.updateIcon() on PeerPages (app:314-323, peer:230-243).
IconThemeChanges ==
  /\ Part = "peer"
  /\ ops < MaxOps
  /\ ops' = ops + 1
  /\ LET newTh == IF pTheme = "adwaita" THEN "breeze" ELSE "adwaita" IN
     /\ pTheme' = newTh
     /\ IF PeerThemeUpdatesIcon /\ pIconGroup # "none"
        THEN LET newIcon == ResolvedIcon(pIconGroup, newTh) IN
             /\ pIconName' = newIcon
             /\ pwStackIcon' = IF pBound THEN newIcon ELSE pwStackIcon
        ELSE UNCHANGED <<pIconName, pwStackIcon>>
  /\ UNCHANGED <<sName, sPrefs, sExit, sFiles, sBound,
                 scInit, scPeerName, scPrefs, scStackTitle, scHost,
                 scExitInit, scExitSub, scExitAct, swTitle, swRoutes, swExitSub, swExitAct, swStackTitle, swStackBadge,
                 pName, pOnline, pExitOpt, pExitNode, pSendFile, pRx, pBound,
                 pcInit, pcPeerVer, pcSendFile, pcOnline, pcExitOpt, pcExitNode, pcStackTitle, pcHost,
                 peInit, peRx, pIconGroup, pwHost, pwSendFile, pwOnline, pwExitOpt, pwExitNode, pwRx,
                 pwStackTitle, pwStackAttn>>

Next ==
  \/ SelfUpdateIPN
  \/ SelfUpdateFiles
  \/ SelfBind
  \/ PeerUpdateIPN
  \/ PeerUpdateEngine
  \/ PeerBind
  \/ IconThemeChanges

Spec == Init /\ [][Next]_vars

\* ---------------- Properties ----------------

TypeOK ==
  /\ sName \in SelfNames /\ sExit \in ExitModes
  /\ pName \in PeerNames /\ pTheme \in Themes

SelfPageMatchesFresh ==
  (Part = "self" /\ scInit) =>
    /\ swTitle = sName
    /\ swRoutes = sPrefs
    /\ swExitSub = ExitSubtitleOf(sExit)
    /\ swExitAct = ExitActivatableOf(sExit)

SelfStackMatchesFresh ==
  (Part = "self" /\ sBound) =>
    /\ swStackBadge = sFiles
    /\ (scInit => swStackTitle = sName)

PeerPageMatchesFresh ==
  (Part = "peer") =>
    /\ (pcInit =>
         /\ pwHost = pName
         /\ pwSendFile = pSendFile
         /\ pwOnline = pOnline
         /\ pwExitOpt = pExitOpt
         /\ pwExitNode = pExitNode)
    /\ (peInit => pwRx = pRx)

PeerStackMatchesFresh ==
  (Part = "peer" /\ pBound /\ pcInit) =>
    /\ pwStackTitle = pName
    /\ pwStackAttn = pExitNode
    /\ pwStackIcon = ResolvedIcon(IconGroupOf(pOnline, pExitOpt, pExitNode), pTheme)
=============================================================================
