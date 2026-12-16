----------------------------- MODULE UIMirrors -----------------------------
\* Formal TLA+ model companion to the GTK mirror tests in verify-ui-mirrors,
\* covering the three UI/local state machines:
\*   - Part = "sidebar": MainWindow sidebar, peer search bar/button/entry,
\*     ShowPage closing search, holdSidebar nesting counter, restack +
\*     stackPages reference management, "peer" action group + PageMenuButton
\*     sensitivity, and CloseRequest/Dispose cleanup (internal/ui/mainwindow.go).
\*   - Part = "list": gobj.List sorted & deduplicated diffing mirror against
\*     GListStore + items finalize map (internal/gobj/list.go).
\*   - Part = "local": single-call state machines — listmodels.UpdateStrings
\*     3-state membership diff (internal/listmodels/listmodels.go),
\*     locale.SanitizeEnvironment (internal/locale/locale.go), and
\*     metadata.ReleaseNotes XML token loop (internal/metadata/metadata.go).
EXTENDS Naturals, Sequences, FiniteSets

CONSTANTS
  Part,                      \* "sidebar" | "list" | "local"
  MaxOps,
  \* Code facts for Part = "sidebar" (internal/ui/mainwindow.go):
  SearchBarClearsQuery,      \* win:198-201 search-mode-enabled=false clears entry & peerQuery
  ShowPageClosesSearch,      \* win:639-641 ShowPage closes search if page not in stackOrder
  HoldSidebarNests,          \* win:219-230 holdSidebar detaches on 0->1 and reattaches on 1->0
  RestackRemovesOld,         \* win:619-622 restack removes pages not in kept prefix from PeersStack
  AddPageUnrefsOldVP,        \* win:234-236 addPage unrefs previous stackPages[name] before overwriting
  VisibleSyncsActions,       \* win:96-109 visible-child-name updates "peer" action group & PageMenuButton
  DisposeUnrefsAll,          \* win:292-305 Dispose unrefs all pages, stackPages, profileModel, profileSortModel
  \* Code facts for Part = "list" (internal/gobj/list.go):
  ListSortsAndCompacts,      \* list:147-148 Set sorts stable by cmp and compacts equal keys
  ListNotifiesChange,        \* list:166-170 equal key with changed value calls setItem + ItemsChanged
  ListInsertUnrefsNew,       \* list:173-177 Insert drops Go's ref to newItem after store refs it
  ListFinalizeDeletesMap,    \* list:32-37 OverrideFinalize deletes o.GoPointer() from items.values
  \* Code facts for Part = "local" (listmodels.go, locale.go, metadata.go):
  UpdateStringsBackward,     \* lm:90-96 removes unwanted items backward, marks kept as inModel
  UpdateStringsDedupNew,     \* lm:98-104 marks newly appended want items inModel so duplicates aren't doubled
  SanitizeSavesLanguage,     \* loc:206-210 copies user pref into LANGUAGE before forcing LC_ALL
  SanitizeFixesLCAll,        \* loc:212-216 sets LC_ALL and unsupported LANG to fallback
  ReleaseDescClearedOnEnd    \* meta:58-65 FALSE on master! </description> outside <release> leaves description=TRUE!

Pages == {"self", "p1", "p2"}
\* For Part = "list": 2 keys ("k1", "k2"), each with value in {"v1", "v2"}.
ListKeys == {"k1", "k2"}

VARIABLES
  \* -------- Part = "sidebar" state --------
  winOpen,         \* window alive (FALSE after CloseRequest/Dispose)
  online,          \* Tailscale online
  p1Online,        \* peer p1 online
  p2Online,        \* peer p2 online
  showOffline,     \* MainWindow.showOffline
  searchBtn,       \* PeerSearchButton.active
  searchMode,      \* PeerSearchBar.search-mode-enabled
  peerQuery,       \* "none" | "p1" | "zzz"
  presentPages,    \* subset of {"offline", "self", "p1", "p2"} in win.pages
  stackSet,        \* subset of presentPages currently in PeersStack / stackOrder
  vpRefs,          \* ghost: live AdwViewStackPage refs held by win.stackPages (0..8)
  pageRefs,        \* ghost: live Page widget refs held by win.pages (0..8)
  visiblePage,     \* "none" | "offline" | Pages
  actionGroup,     \* "none" | "self" | "p1" | "p2" (offline has nil actions)
  menuSensitive,   \* PageMenuButton.sensitive
  holdDepth,       \* win.sidebarHold (0..2)
  sidebarAttached, \* PeersSidebar.GetStack() != nil
  showPageFailed,  \* ghost: ShowPage(p) failed even though p is visible when search is off

  \* -------- Part = "list" state --------
  lAlive,          \* List not yet Unref'd
  lEntries,        \* [ListKeys -> {"none", "v1", "v2"}]
  lStore,          \* [ListKeys -> {"none", "v1", "v2"}]
  lRowShown,       \* [ListKeys -> {"none", "v1", "v2"}] what ListBox row displays
  lItemId,         \* [ListKeys -> Nat] pointer identity of store item per key
  lNextId,         \* monotonic id allocator
  lMapLive,        \* count of live entries in global items.values map
  lLeakedItem,     \* ghost: TRUE if store item ref wasn't dropped after Insert

  \* -------- Part = "local" state --------
  \* 1) listmodels.UpdateStrings
  lmModel,         \* sequence of strings from {"a", "b"} (len 0..2)
  lmBad,           \* ghost: TRUE if UpdateStrings output violates set/order/dedup spec
  \* 2) locale.SanitizeEnvironment
  locDone,         \* checked at least once
  locBad,          \* ghost: TRUE if SanitizeEnvironment leaves invalid libc locale or loses language
  \* 3) metadata.ReleaseNotes
  rnPhase,         \* "comp_desc_open" | "comp_desc_close" | "rel_open" | "rel_url" | "rel_desc_open" | "rel_body" | "rel_desc_close" | "done"
  rnRelease,       \* BOOLEAN: release != ""
  rnDesc,          \* BOOLEAN: description flag
  rnWroteExtra,    \* ghost: TRUE if <url> or anything outside <release><description> was written!
  rnWroteBody,     \* ghost: TRUE if actual release description body was written

  ops

vars == <<
  winOpen, online, p1Online, p2Online, showOffline, searchBtn, searchMode, peerQuery,
  presentPages, stackSet, vpRefs, pageRefs, visiblePage, actionGroup, menuSensitive,
  holdDepth, sidebarAttached, showPageFailed,
  lAlive, lEntries, lStore, lRowShown, lItemId, lNextId, lMapLive, lLeakedItem,
  lmModel, lmBad, locDone, locBad, rnPhase, rnRelease, rnDesc, rnWroteExtra, rnWroteBody, ops
>>

\* Expected visible set in PeersStack for Part = "sidebar"
ExpectedStack(on, p1On, p2On, showOff, q) ==
  IF ~on THEN {"offline"}
  ELSE IF q = "none" THEN
    {"self"} \cup (IF p1On \/ showOff THEN {"p1"} ELSE {})
             \cup (IF p2On \/ showOff THEN {"p2"} ELSE {})
  ELSE IF q = "p1" THEN {"p1"}
  ELSE {}

PageHasActions(p) == p \in {"self", "p1", "p2"}

PickVisible(vis, stk) ==
  IF vis \in stk THEN vis
  ELSE IF stk = {} THEN "none"
  ELSE IF "offline" \in stk THEN "offline"
  ELSE IF "self" \in stk THEN "self"
  ELSE IF "p1" \in stk THEN "p1"
  ELSE "p2"

Init ==
  /\ winOpen = TRUE
  /\ online = TRUE
  /\ p1Online = TRUE
  /\ p2Online = FALSE
  /\ showOffline = TRUE
  /\ searchBtn = FALSE
  /\ searchMode = FALSE
  /\ peerQuery = "none"
  /\ presentPages = {"self", "p1", "p2"}
  /\ stackSet = {"self", "p1", "p2"}
  /\ vpRefs = 3
  /\ pageRefs = 3
  /\ visiblePage = "self"
  /\ actionGroup = "self"
  /\ menuSensitive = TRUE
  /\ holdDepth = 0
  /\ sidebarAttached = TRUE
  /\ showPageFailed = FALSE
  /\ lAlive = TRUE
  /\ lEntries = [k \in ListKeys |-> "none"]
  /\ lStore = [k \in ListKeys |-> "none"]
  /\ lRowShown = [k \in ListKeys |-> "none"]
  /\ lItemId = [k \in ListKeys |-> 0]
  /\ lNextId = 1
  /\ lMapLive = 0
  /\ lLeakedItem = FALSE
  /\ lmModel = <<>>
  /\ lmBad = FALSE
  /\ locDone = FALSE
  /\ locBad = FALSE
  /\ rnPhase = "comp_desc_open"
  /\ rnRelease = FALSE
  /\ rnDesc = FALSE
  /\ rnWroteExtra = FALSE
  /\ rnWroteBody = FALSE
  /\ ops = 0

\* ---------------- Part = "sidebar" actions ----------------

ApplySidebarLayout(on, p1On, p2On, showOff, q) ==
  LET pres == IF on THEN {"self", "p1", "p2"} ELSE {"offline"}
      exp  == ExpectedStack(on, p1On, p2On, showOff, q)
      \* Restack removes pages not in exp (unless ~RestackRemovesOld)
      stk  == IF RestackRemovesOld THEN exp ELSE (stackSet \cup exp)
      vis  == PickVisible(visiblePage, stk)
      \* addPage unrefs old vp if AddPageUnrefsOldVP
      addedToStack == exp \ stackSet
      extraVPs == IF AddPageUnrefsOldVP THEN 0 ELSE Cardinality(addedToStack)
      \* holdSidebar nests (updatePages + restack + applySections): depth 0->1->2->1->0
      stillAttached == IF HoldSidebarNests THEN TRUE ELSE FALSE
  IN
  /\ presentPages' = pres
  /\ stackSet' = stk
  /\ pageRefs' = Cardinality(pres)
  /\ vpRefs' = IF AddPageUnrefsOldVP THEN Cardinality(pres) ELSE vpRefs + extraVPs
  /\ visiblePage' = vis
  /\ actionGroup' = IF VisibleSyncsActions /\ PageHasActions(vis) THEN vis
                    ELSE IF VisibleSyncsActions THEN "none"
                    ELSE actionGroup
  /\ menuSensitive' = IF VisibleSyncsActions THEN PageHasActions(vis) ELSE menuSensitive
  /\ sidebarAttached' = stillAttached
  /\ holdDepth' = 0

SidebarToggleOnline ==
  /\ Part = "sidebar" /\ winOpen /\ ops < MaxOps
  /\ ops' = ops + 1
  /\ online' = ~online
  /\ ApplySidebarLayout(~online, p1Online, p2Online, showOffline, peerQuery)
  /\ UNCHANGED <<winOpen, p1Online, p2Online, showOffline, searchBtn, searchMode, peerQuery,
                 showPageFailed,
                 lAlive, lEntries, lStore, lRowShown, lItemId, lNextId, lMapLive, lLeakedItem,
                 lmModel, lmBad, locDone, locBad, rnPhase, rnRelease, rnDesc, rnWroteExtra, rnWroteBody>>

SidebarToggleShowOffline ==
  /\ Part = "sidebar" /\ winOpen /\ ops < MaxOps
  /\ ops' = ops + 1
  /\ showOffline' = ~showOffline
  /\ ApplySidebarLayout(online, p1Online, p2Online, ~showOffline, peerQuery)
  /\ UNCHANGED <<winOpen, online, p1Online, p2Online, searchBtn, searchMode, peerQuery,
                 showPageFailed,
                 lAlive, lEntries, lStore, lRowShown, lItemId, lNextId, lMapLive, lLeakedItem,
                 lmModel, lmBad, locDone, locBad, rnPhase, rnRelease, rnDesc, rnWroteExtra, rnWroteBody>>

SidebarOpenOrCloseSearch ==
  /\ Part = "sidebar" /\ winOpen /\ ops < MaxOps
  /\ ops' = ops + 1
  /\ LET nextMode == ~searchMode
         nextQ == IF ~nextMode /\ SearchBarClearsQuery THEN "none" ELSE peerQuery
     IN
     /\ searchMode' = nextMode
     /\ searchBtn' = nextMode
     /\ peerQuery' = nextQ
     /\ ApplySidebarLayout(online, p1Online, p2Online, showOffline, nextQ)
  /\ UNCHANGED <<winOpen, online, p1Online, p2Online, showOffline, showPageFailed,
                 lAlive, lEntries, lStore, lRowShown, lItemId, lNextId, lMapLive, lLeakedItem,
                 lmModel, lmBad, locDone, locBad, rnPhase, rnRelease, rnDesc, rnWroteExtra, rnWroteBody>>

SidebarTypeQuery ==
  /\ Part = "sidebar" /\ winOpen /\ searchMode /\ ops < MaxOps
  /\ \E q \in {"none", "p1", "zzz"} \ {peerQuery} :
       /\ ops' = ops + 1
       /\ peerQuery' = q
       /\ ApplySidebarLayout(online, p1Online, p2Online, showOffline, q)
  /\ UNCHANGED <<winOpen, online, p1Online, p2Online, showOffline, searchBtn, searchMode,
                 showPageFailed,
                 lAlive, lEntries, lStore, lRowShown, lItemId, lNextId, lMapLive, lLeakedItem,
                 lmModel, lmBad, locDone, locBad, rnPhase, rnRelease, rnDesc, rnWroteExtra, rnWroteBody>>

SidebarShowPage ==
  /\ Part = "sidebar" /\ winOpen /\ online /\ ops < MaxOps
  /\ \E target \in {"self", "p1"} :
       /\ ops' = ops + 1
       /\ LET needClose == ~(target \in stackSet)
              nextMode == IF needClose /\ ShowPageClosesSearch THEN FALSE ELSE searchMode
              nextQ == IF needClose /\ ShowPageClosesSearch /\ SearchBarClearsQuery THEN "none" ELSE peerQuery
              stk == ExpectedStack(online, p1Online, p2Online, showOffline, nextQ)
              ok == target \in stk
          IN
          /\ searchMode' = nextMode
          /\ searchBtn' = nextMode
          /\ peerQuery' = nextQ
          /\ stackSet' = IF RestackRemovesOld THEN stk ELSE (stackSet \cup stk)
          /\ visiblePage' = IF ok THEN target ELSE visiblePage
          /\ actionGroup' = IF VisibleSyncsActions /\ ok THEN target ELSE actionGroup
          /\ menuSensitive' = IF VisibleSyncsActions /\ ok THEN TRUE ELSE menuSensitive
          /\ showPageFailed' = (showPageFailed \/ ~ok)
  /\ UNCHANGED <<winOpen, online, p1Online, p2Online, showOffline, presentPages, vpRefs, pageRefs,
                 holdDepth, sidebarAttached,
                 lAlive, lEntries, lStore, lRowShown, lItemId, lNextId, lMapLive, lLeakedItem,
                 lmModel, lmBad, locDone, locBad, rnPhase, rnRelease, rnDesc, rnWroteExtra, rnWroteBody>>

SidebarCloseWindow ==
  /\ Part = "sidebar" /\ winOpen /\ ops < MaxOps
  /\ ops' = ops + 1
  /\ winOpen' = FALSE
  /\ IF DisposeUnrefsAll
     THEN /\ pageRefs' = 0 /\ vpRefs' = 0 /\ presentPages' = {} /\ stackSet' = {}
     ELSE UNCHANGED <<pageRefs, vpRefs, presentPages, stackSet>>
  /\ UNCHANGED <<online, p1Online, p2Online, showOffline, searchBtn, searchMode, peerQuery,
                 visiblePage, actionGroup, menuSensitive, holdDepth, sidebarAttached, showPageFailed,
                 lAlive, lEntries, lStore, lRowShown, lItemId, lNextId, lMapLive, lLeakedItem,
                 lmModel, lmBad, locDone, locBad, rnPhase, rnRelease, rnDesc, rnWroteExtra, rnWroteBody>>

\* ---------------- Part = "list" actions (internal/gobj/list.go) ----------------

ListSet ==
  /\ Part = "list" /\ lAlive /\ ops < MaxOps
  /\ \E want \in [ListKeys -> {"none", "v1", "v2"}] :
       /\ ops' = ops + 1
       /\ LET \* If ~ListSortsAndCompacts, duplicate/unsorted input could mismatch store
              newEntries == want
              newStore == IF ListSortsAndCompacts THEN want ELSE lStore
              \* For each key: if present before & after with same value, keep lItemId.
              \* If changed value: keep lItemId, update row iff ListNotifiesChange.
              \* If newly added: allocate new id; leak if ~ListInsertUnrefsNew.
              added == {k \in ListKeys : lEntries[k] = "none" /\ want[k] # "none"}
              removed == {k \in ListKeys : lEntries[k] # "none" /\ want[k] = "none"}
              newIds == [k \in ListKeys |->
                          IF want[k] = "none" THEN 0
                          ELSE IF lEntries[k] # "none" THEN lItemId[k]
                          ELSE lNextId + (IF k = "k1" THEN 0 ELSE 1)]
              newRows == [k \in ListKeys |->
                           IF want[k] = "none" THEN "none"
                           ELSE IF lEntries[k] = "none" THEN want[k]
                           ELSE IF lEntries[k] = want[k] THEN lRowShown[k]
                           ELSE IF ListNotifiesChange THEN want[k] ELSE lRowShown[k]]
              freed == IF ListFinalizeDeletesMap /\ ListInsertUnrefsNew THEN Cardinality(removed) ELSE 0
          IN
          /\ lEntries' = newEntries
          /\ lStore' = newStore
          /\ lRowShown' = newRows
          /\ lItemId' = newIds
          /\ lNextId' = lNextId + Cardinality(added)
          /\ lMapLive' = lMapLive + Cardinality(added) - freed
          /\ lLeakedItem' = (lLeakedItem \/ (~ListInsertUnrefsNew /\ added # {}))
  /\ UNCHANGED <<winOpen, online, p1Online, p2Online, showOffline, searchBtn, searchMode, peerQuery,
                 presentPages, stackSet, vpRefs, pageRefs, visiblePage, actionGroup, menuSensitive,
                 holdDepth, sidebarAttached, showPageFailed, lAlive,
                 lmModel, lmBad, locDone, locBad, rnPhase, rnRelease, rnDesc, rnWroteExtra, rnWroteBody>>

ListUnref ==
  /\ Part = "list" /\ lAlive /\ ops < MaxOps
  /\ ops' = ops + 1
  /\ lAlive' = FALSE
  /\ LET kept == Cardinality({k \in ListKeys : lEntries[k] # "none"}) IN
     /\ lEntries' = [k \in ListKeys |-> "none"]
     /\ lStore' = [k \in ListKeys |-> "none"]
     /\ lRowShown' = [k \in ListKeys |-> "none"]
     /\ lMapLive' = IF ListFinalizeDeletesMap /\ ~lLeakedItem THEN 0 ELSE lMapLive
  /\ UNCHANGED <<winOpen, online, p1Online, p2Online, showOffline, searchBtn, searchMode, peerQuery,
                 presentPages, stackSet, vpRefs, pageRefs, visiblePage, actionGroup, menuSensitive,
                 holdDepth, sidebarAttached, showPageFailed, lItemId, lNextId, lLeakedItem,
                 lmModel, lmBad, locDone, locBad, rnPhase, rnRelease, rnDesc, rnWroteExtra, rnWroteBody>>

\* ---------------- Part = "local" actions (listmodels, locale, metadata) ----------------

\* listmodels.UpdateStrings on a 2-element alphabet {"a", "b"} including duplicate input <<"a","a">>.
LocalUpdateStrings ==
  /\ Part = "local" /\ ops < MaxOps
  /\ \E want \in {<<>>, <<"a">>, <<"b">>, <<"a","b">>, <<"b","a">>, <<"a","a">>} :
       /\ ops' = ops + 1
       /\ LET wantSet == {want[i] : i \in 1..Len(want)}
              \* Step 1: keep items in lmModel that are in wantSet
              kept == IF ~UpdateStringsBackward THEN lmModel
                      ELSE SelectSeq(lmModel, LAMBDA x : x \in wantSet)
              keptSet == {kept[i] : i \in 1..Len(kept)}
              \* Step 2: append items in want not yet in keptSet (deduped if UpdateStringsDedupNew)
              aNew == "a" \in wantSet /\ ~("a" \in keptSet)
              bNew == "b" \in wantSet /\ ~("b" \in keptSet)
              appended ==
                IF want = <<"a","a">> /\ ~UpdateStringsDedupNew /\ aNew THEN <<"a","a">>
                ELSE IF want = <<"b","a">> THEN
                  (IF bNew THEN <<"b">> ELSE <<>>) \o (IF aNew THEN <<"a">> ELSE <<>>)
                ELSE
                  (IF aNew THEN <<"a">> ELSE <<>>) \o (IF bNew THEN <<"b">> ELSE <<>>)
              res == kept \o appended
              resSet == {res[i] : i \in 1..Len(res)}
              noDups == \A i, j \in 1..Len(res) : i # j => res[i] # res[j]
          IN
          /\ lmModel' = res
          /\ lmBad' = (lmBad \/ (resSet # wantSet) \/ ~noDups)
  /\ UNCHANGED <<winOpen, online, p1Online, p2Online, showOffline, searchBtn, searchMode, peerQuery,
                 presentPages, stackSet, vpRefs, pageRefs, visiblePage, actionGroup, menuSensitive,
                 holdDepth, sidebarAttached, showPageFailed,
                 lAlive, lEntries, lStore, lRowShown, lItemId, lNextId, lMapLive, lLeakedItem,
                 locDone, locBad, rnPhase, rnRelease, rnDesc, rnWroteExtra, rnWroteBody>>

\* locale.SanitizeEnvironment over combinations of (LANGUAGE, LC_ALL, LANG) in {empty, valid_en, bad_ja}.
LocalSanitizeLocale ==
  /\ Part = "local" /\ ~locDone
  /\ \E envLanguage \in {"", "es"}, envLCAll \in {"", "en", "bad_ja"}, envLang \in {"", "en", "bad_ja"} :
       LET needs == (envLCAll = "bad_ja") \/ (envLang = "bad_ja")
           pref == IF envLanguage # "" THEN envLanguage
                   ELSE IF envLCAll # "" THEN envLCAll
                   ELSE envLang
           outLanguage == IF needs /\ envLanguage = "" /\ pref # "" /\ SanitizeSavesLanguage
                          THEN pref ELSE envLanguage
           outLCAll == IF needs /\ SanitizeFixesLCAll THEN "C.UTF-8" ELSE envLCAll
           outLang == IF needs /\ envLang = "bad_ja" /\ SanitizeFixesLCAll THEN "C.UTF-8" ELSE envLang
           \* libc OK iff LC_ALL is valid (overrides everything) or neither LC_ALL nor LANG is bad_ja
           libcOK == (outLCAll = "C.UTF-8" \/ outLCAll = "en") \/ (outLCAll = "" /\ outLang # "bad_ja")
           \* language preference preserved iff pref != "" implies outLanguage != "" (when sanitized)
           langOK == (~needs \/ pref = "" \/ outLanguage # "")
       IN
       /\ locDone' = TRUE
       /\ locBad' = (locBad \/ ~libcOK \/ ~langOK)
  /\ UNCHANGED <<winOpen, online, p1Online, p2Online, showOffline, searchBtn, searchMode, peerQuery,
                 presentPages, stackSet, vpRefs, pageRefs, visiblePage, actionGroup, menuSensitive,
                 holdDepth, sidebarAttached, showPageFailed,
                 lAlive, lEntries, lStore, lRowShown, lItemId, lNextId, lMapLive, lLeakedItem,
                 lmModel, lmBad, rnPhase, rnRelease, rnDesc, rnWroteExtra, rnWroteBody, ops>>

\* metadata.ReleaseNotes XML token loop on a metainfo with component <description>
\* followed by <release version="v1"><url>...</url><description><p>ok</p></description></release>.
LocalReleaseNotesStep ==
  /\ Part = "local" /\ rnPhase # "done"
  /\ CASE rnPhase = "comp_desc_open" ->
            /\ rnDesc' = TRUE
            /\ rnPhase' = "comp_desc_close"
            /\ UNCHANGED <<rnRelease, rnWroteExtra, rnWroteBody>>
       [] rnPhase = "comp_desc_close" ->
            /\ rnDesc' = IF ReleaseDescClearedOnEnd THEN FALSE ELSE rnDesc
            /\ rnPhase' = "rel_open"
            /\ UNCHANGED <<rnRelease, rnWroteExtra, rnWroteBody>>
       [] rnPhase = "rel_open" ->
            /\ rnRelease' = TRUE
            /\ rnPhase' = "rel_url"
            /\ UNCHANGED <<rnDesc, rnWroteExtra, rnWroteBody>>
       [] rnPhase = "rel_url" ->
            \* An element (<url type="details">) inside <release> BEFORE <description>!
            /\ rnWroteExtra' = (rnWroteExtra \/ (rnRelease /\ rnDesc))
            /\ rnPhase' = "rel_desc_open"
            /\ UNCHANGED <<rnRelease, rnDesc, rnWroteBody>>
       [] rnPhase = "rel_desc_open" ->
            /\ rnDesc' = TRUE
            /\ rnPhase' = "rel_body"
            /\ UNCHANGED <<rnRelease, rnWroteExtra, rnWroteBody>>
       [] rnPhase = "rel_body" ->
            /\ rnWroteBody' = (rnWroteBody \/ (rnRelease /\ rnDesc))
            /\ rnPhase' = "rel_desc_close"
            /\ UNCHANGED <<rnRelease, rnDesc, rnWroteExtra>>
       [] rnPhase = "rel_desc_close" ->
            /\ rnPhase' = "done"
            /\ UNCHANGED <<rnRelease, rnDesc, rnWroteExtra, rnWroteBody>>
  /\ UNCHANGED <<winOpen, online, p1Online, p2Online, showOffline, searchBtn, searchMode, peerQuery,
                 presentPages, stackSet, vpRefs, pageRefs, visiblePage, actionGroup, menuSensitive,
                 holdDepth, sidebarAttached, showPageFailed,
                 lAlive, lEntries, lStore, lRowShown, lItemId, lNextId, lMapLive, lLeakedItem,
                 lmModel, lmBad, locDone, locBad, ops>>

Next ==
  \/ SidebarToggleOnline \/ SidebarToggleShowOffline \/ SidebarOpenOrCloseSearch
  \/ SidebarTypeQuery \/ SidebarShowPage \/ SidebarCloseWindow
  \/ ListSet \/ ListUnref
  \/ LocalUpdateStrings \/ LocalSanitizeLocale \/ LocalReleaseNotesStep

Spec == Init /\ [][Next]_vars

\* ---------------- Properties ----------------

TypeOK ==
  /\ winOpen \in BOOLEAN /\ online \in BOOLEAN
  /\ lAlive \in BOOLEAN

\* Sidebar properties:
SidebarMatchesLayout ==
  (Part = "sidebar" /\ winOpen) =>
    /\ stackSet = ExpectedStack(online, p1Online, p2Online, showOffline, peerQuery)
    /\ searchBtn = searchMode
    /\ (~searchMode => peerQuery = "none")
    /\ (holdDepth = 0 /\ sidebarAttached)

ShowPageRevealsTarget ==
  (Part = "sidebar") => ~showPageFailed

ActionsMatchVisible ==
  (Part = "sidebar" /\ winOpen) =>
    /\ (PageHasActions(visiblePage) => (actionGroup = visiblePage /\ menuSensitive))
    /\ (~PageHasActions(visiblePage) => (actionGroup = "none" /\ ~menuSensitive))

SidebarRefsClean ==
  (Part = "sidebar") =>
    /\ (winOpen => vpRefs = Cardinality(presentPages))
    /\ (~winOpen => (pageRefs = 0 /\ vpRefs = 0))

\* List properties:
ListMatchesStoreAndRows ==
  (Part = "list" /\ lAlive) =>
    /\ lEntries = lStore
    /\ lRowShown = lEntries

ListNoItemLeak ==
  (Part = "list") =>
    /\ ~lLeakedItem
    /\ (lAlive => lMapLive = Cardinality({k \in ListKeys : lEntries[k] # "none"}))
    /\ (~lAlive => lMapLive = 0)

\* Local single-call state machine properties:
UpdateStringsCorrect == (Part = "local") => ~lmBad
SanitizeLocaleCorrect == (Part = "local") => ~locBad
ReleaseNotesOnlyFromReleaseDesc == (Part = "local") => ~rnWroteExtra
=============================================================================
