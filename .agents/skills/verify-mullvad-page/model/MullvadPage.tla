---------------------------- MODULE MullvadPage ----------------------------
\* MullvadPage's two-mode grouped/flat search reparenting, mark-and-sweep
\* Update of node rows and country expanders, current exit node country
\* marker and sidebar chrome, and Reveal with its 300ms expanderRevealDelay
\* focus timer.
\*
\* Trayscale paths: mv = internal/ui/mullvadpage.go.
\*
\* Models 3 Mullvad exit nodes (n1, n2, n3) across 2 countries (US, DE) with
\* add/remove, in-place hostname/country edit, exit-node changes, searches
\* ("none", "usa", "host301", "zzz"), and Reveal(n2) with its delayed focus
\* callback racing against Update and new searches.
EXTENDS Naturals, FiniteSets

CONSTANTS
  MaxOps,
  MaxEdits,                 \* in-place node hostname/country edits while present
  \* Code facts read from internal/ui/mullvadpage.go:
  UpdateSweepsMissing,      \* mv:203-209 Update deletes rows whose seen != gen
  RemoveDropsEmptyCountry,  \* mv:352-363 removeNodeRow removes country expander when last node leaves
  UpdateClearsOldCountry,   \* mv:211-214 Update clears subtitle on old activeCountry expander
  UpdateMovesEditedCountry, \* mv:183-194 in-place NodeView edit moves row to new country (FALSE on master!)
  UpdateResearchesEdited,   \* mv:183-194 in-place NodeView edit sets nodesChanged/rescores (FALSE on master!)
  ApplySearchFlattens,      \* mv:262,324-342 applySearch reparents rows via setNodeFlat(node, searching)
  ApplySearchLongTitle,     \* mv:261,311-322 setNodeTitle uses long name while searching, city otherwise
  ApplySearchShowsEmpty,    \* mv:265-270 applySearch toggles LocationList/EmptyLabel on empty
  UpdateSetsStackChrome,    \* mv:221-239 Update sets stackTitle and needsAttention
  RevealClearsSearch,       \* mv:289-292 Reveal clears SearchEntry/query when searching()
  RevealExpandsCountry,     \* mv:298-304 Reveal expands collapsed country expander & arms 300ms timer
  RevealChecksBeforeFocus,  \* mv:293-297 focus callback checks page.exitNodes[id] == node
  RevealChecksNotSearching  \* mv:293-297 focus callback skips GrabFocus if user started searching (FALSE on master!)

Nodes == {"n1", "n2", "n3"}
Countries == {"US", "DE"}
Queries == {"none", "usa", "host301", "zzz"}

\* Does node with (country, host) match query q?
Matches(country, host, q) ==
  CASE q = "none"    -> TRUE
    [] q = "usa"     -> country = "US"
    [] q = "host301" -> host = "h301"
    [] q = "zzz"     -> FALSE

VARIABLES
  \* Tailnet truth
  tPresent,     \* [Nodes -> BOOLEAN]
  tCountry,     \* [Nodes -> Countries]
  tHost,        \* [Nodes -> {"h1", "h301"}]
  tExit,        \* {"none"} \cup Nodes

  \* MullvadPage internal state (mullvadpage.go:45-55, 500-514)
  query,        \* Queries
  rPresent,     \* [Nodes -> BOOLEAN] in page.exitNodes
  rCountry,     \* [Nodes -> Countries] row.country (which expander owns it when !flat)
  rFlat,        \* [Nodes -> BOOLEAN] row.flat (TRUE = in LocationList, FALSE = in country expander)
  rLongTitle,   \* [Nodes -> BOOLEAN] row.title uses long location name vs short city
  rMatch,       \* [Nodes -> BOOLEAN] row.match cached from last applySearch
  rHost,        \* [Nodes -> {"h1", "h301"}] row.hostname
  expExists,    \* [Countries -> BOOLEAN] country expander in page.locations
  expExpanded,  \* [Countries -> BOOLEAN] expander expanded state
  expMarked,    \* [Countries -> BOOLEAN] expander has "Current exit node location" subtitle
  activeCountry,\* {"none"} \cup Countries (page.activeCountry)
  emptyShown,   \* BOOLEAN (page.empty -> EmptyLabel visible, LocationList hidden)
  stackTitle,   \* {"default"} \cup Countries (simplified long location / default title)
  needsAttn,    \* BOOLEAN (page.needsAttention)

  \* Reveal delayed focus timer (mullvadpage.go:284-309)
  revealTimer,  \* "none" | "timeout" | "idle"
  revealTarget, \* {"none"} \cup Nodes
  revealAlive,  \* BOOLEAN: FALSE once the captured *mullvadExitNodeRow pointer is removed
  focusedNode,  \* {"none"} \cup Nodes
  focusHidden,  \* ghost: TRUE if Reveal's focus callback grabbed focus on a hidden/removed row

  \* Ghost trackers
  editedInPlace,\* BOOLEAN: an in-place edit occurred in this trace
  ops, edits

vars == <<
  tPresent, tCountry, tHost, tExit,
  query, rPresent, rCountry, rFlat, rLongTitle, rMatch, rHost,
  expExists, expExpanded, expMarked, activeCountry, emptyShown, stackTitle, needsAttn,
  revealTimer, revealTarget, revealAlive, focusedNode, focusHidden, editedInPlace, ops, edits
>>

Init ==
  /\ tPresent = [n \in Nodes |-> TRUE]
  /\ tCountry = [n \in Nodes |-> IF n = "n3" THEN "DE" ELSE "US"]
  /\ tHost = [n \in Nodes |-> "h1"]
  /\ tExit = "none"
  /\ query = "none"
  /\ rPresent = [n \in Nodes |-> TRUE]
  /\ rCountry = [n \in Nodes |-> IF n = "n3" THEN "DE" ELSE "US"]
  /\ rFlat = [n \in Nodes |-> FALSE]
  /\ rLongTitle = [n \in Nodes |-> FALSE]
  /\ rMatch = [n \in Nodes |-> TRUE]
  /\ rHost = [n \in Nodes |-> "h1"]
  /\ expExists = [c \in Countries |-> TRUE]
  /\ expExpanded = [c \in Countries |-> FALSE]
  /\ expMarked = [c \in Countries |-> FALSE]
  /\ activeCountry = "none"
  /\ emptyShown = FALSE
  /\ stackTitle = "default"
  /\ needsAttn = FALSE
  /\ revealTimer = "none"
  /\ revealTarget = "none"
  /\ revealAlive = FALSE
  /\ focusedNode = "none"
  /\ focusHidden = FALSE
  /\ editedInPlace = FALSE
  /\ ops = 0
  /\ edits = 0

\* ---------------- Helpers matching mullvadpage.go ----------------

\* applySearch() (mv:247-276) given query q and current rows (rP, rC, rH, rF, rL).
DoApplySearch(q, rP, rC, rH, rF, rL) ==
  LET searching == q # "none"
      newMatch == [n \in Nodes |-> IF rP[n] THEN Matches(rC[n], rH[n], q) ELSE FALSE]
      anyMatch == \E n \in Nodes : rP[n] /\ newMatch[n]
      newFlat  == [n \in Nodes |-> IF rP[n] THEN (IF ApplySearchFlattens THEN searching ELSE rF[n]) ELSE FALSE]
      newLong  == [n \in Nodes |-> IF rP[n] THEN (IF ApplySearchLongTitle THEN searching ELSE FALSE) ELSE FALSE]
      newEmpty == IF ApplySearchShowsEmpty THEN (searching /\ ~anyMatch) ELSE FALSE
  IN [match |-> newMatch, flat |-> newFlat, long |-> newLong, empty |-> newEmpty]

\* Apply MullvadPage.Update(status) for tailnet (tP, tC, tH, tE) (mv:146-245).
DoUpdate(tP, tC, tH, tE) ==
  LET searching == query # "none"
      \* Step 1: add new rows or update existing rows in place
      added == {n \in Nodes : tP[n] /\ ~rPresent[n]}
      removed == {n \in Nodes : ~tP[n] /\ rPresent[n] /\ UpdateSweepsMissing}
      edited == {n \in Nodes : tP[n] /\ rPresent[n] /\ (tC[n] # rCountry[n] \/ tH[n] # rHost[n])}
      rP1 == [n \in Nodes |-> IF n \in added THEN TRUE
                              ELSE IF n \in removed THEN FALSE
                              ELSE rPresent[n]]
      rC1 == [n \in Nodes |-> IF n \in added THEN tC[n]
                              ELSE IF n \in edited /\ UpdateMovesEditedCountry THEN tC[n]
                              ELSE rCountry[n]]
      rH1 == [n \in Nodes |-> IF tP[n] THEN tH[n] ELSE rHost[n]]
      rF1 == [n \in Nodes |-> IF n \in added THEN searching
                              ELSE IF n \in removed THEN FALSE
                              ELSE rFlat[n]]
      rL1 == [n \in Nodes |-> IF n \in added THEN FALSE
                              ELSE IF n \in edited THEN (IF ApplySearchLongTitle THEN searching ELSE FALSE)
                              ELSE rLongTitle[n]]
      \* Expander creation on add (or country move if UpdateMovesEditedCountry), removal when empty
      expAfterAdd == [c \in Countries |->
                       expExists[c] \/ (\E n \in added : tC[n] = c) \/
                       (UpdateMovesEditedCountry /\ \E n \in edited : tC[n] = c)]
      exp1 == [c \in Countries |->
                IF ~expAfterAdd[c] THEN FALSE
                ELSE IF \E n \in Nodes : rP1[n] /\ rC1[n] = c THEN TRUE
                ELSE ~RemoveDropsEmptyCountry]
      expExp1 == [c \in Countries |-> IF exp1[c] THEN expExpanded[c] ELSE FALSE]
      \* Active country exit marker (mv:211-219)
      exitC == IF tE # "none" THEN (IF tP[tE] THEN tC[tE] ELSE "none") ELSE "none"
      oldActiveCleared == IF activeCountry # "none"
                          THEN (IF ~exp1[activeCountry] THEN "none" ELSE activeCountry)
                          ELSE "none"
      expM1 == [c \in Countries |->
                 IF ~exp1[c] THEN FALSE
                 ELSE IF oldActiveCleared = exitC THEN expMarked[c]
                 ELSE IF c = exitC THEN TRUE
                 ELSE IF c = oldActiveCleared /\ UpdateClearsOldCountry THEN FALSE
                 ELSE expMarked[c]]
      \* Sidebar chrome (mv:221-239)
      stT == IF UpdateSetsStackChrome THEN (IF exitC # "none" THEN exitC ELSE "default") ELSE stackTitle
      stA == IF UpdateSetsStackChrome THEN (exitC # "none") ELSE needsAttn
      \* Run applySearch iff nodesChanged (or edited /\ UpdateResearchesEdited)
      nodesCh == (added # {}) \/ (removed # {}) \/ (UpdateResearchesEdited /\ edited # {})
      sr == IF nodesCh
            THEN DoApplySearch(query, rP1, rC1, rH1, rF1, rL1)
            ELSE [match |-> rMatch, flat |-> rF1, long |-> rL1, empty |-> emptyShown]
  IN [
    rP |-> rP1, rC |-> rC1, rH |-> rH1, rF |-> sr.flat, rL |-> sr.long,
    rM |-> sr.match, exp |-> exp1, expExp |-> expExp1, expM |-> expM1,
    actC |-> exitC, empty |-> sr.empty, stT |-> stT, stA |-> stA
  ]

ApplyUpdateResult(u) ==
  /\ rPresent' = u.rP
  /\ rCountry' = u.rC
  /\ rHost' = u.rH
  /\ rFlat' = u.rF
  /\ rLongTitle' = u.rL
  /\ rMatch' = u.rM
  /\ expExists' = u.exp
  /\ expExpanded' = u.expExp
  /\ expMarked' = u.expM
  /\ activeCountry' = u.actC
  /\ emptyShown' = u.empty
  /\ stackTitle' = u.stT
  /\ needsAttn' = u.stA

\* ---------------- Actions ----------------

\* A node joins or leaves the tailnet.
ToggleNodePresence(n) ==
  /\ ops < MaxOps
  /\ ops' = ops + 1
  /\ LET tP == [tPresent EXCEPT ![n] = ~@]
         tE == IF ~tP[n] /\ tExit = n THEN "none" ELSE tExit
         u  == DoUpdate(tP, tCountry, tHost, tE)
     IN
     /\ tPresent' = tP
     /\ tExit' = tE
     /\ ApplyUpdateResult(u)
     /\ revealAlive' = IF revealTarget = n /\ ~u.rP[n] THEN FALSE ELSE revealAlive
  /\ UNCHANGED <<tCountry, tHost, query, revealTimer, revealTarget, focusedNode,
                 focusHidden, editedInPlace, edits>>

\* In-place edit: n1 changes hostname ("h1" <-> "h301") or n2 changes country ("US" <-> "DE").
EditNodeInPlace ==
  /\ ops < MaxOps
  /\ edits < MaxEdits
  /\ ops' = ops + 1
  /\ edits' = edits + 1
  /\ editedInPlace' = TRUE
  /\ \/ /\ tPresent["n1"]
        /\ LET tH == [tHost EXCEPT !["n1"] = IF @ = "h1" THEN "h301" ELSE "h1"]
               u  == DoUpdate(tPresent, tCountry, tH, tExit)
           IN /\ tHost' = tH
              /\ ApplyUpdateResult(u)
              /\ UNCHANGED tCountry
     \/ /\ tPresent["n2"]
        /\ LET tC == [tCountry EXCEPT !["n2"] = IF @ = "US" THEN "DE" ELSE "US"]
               u  == DoUpdate(tPresent, tC, tHost, tExit)
           IN /\ tCountry' = tC
              /\ ApplyUpdateResult(u)
              /\ UNCHANGED tHost
  /\ UNCHANGED <<tPresent, tExit, query, revealTimer, revealTarget, revealAlive, focusedNode, focusHidden>>

\* Exit node switches to n1, n3, or none.
ChangeExitNode ==
  /\ ops < MaxOps
  /\ \E e \in ({"none", "n1", "n3"} \ {tExit}) :
       /\ IF e = "none" THEN TRUE ELSE tPresent[e]
       /\ ops' = ops + 1
       /\ tExit' = e
       /\ ApplyUpdateResult(DoUpdate(tPresent, tCountry, tHost, e))
  /\ UNCHANGED <<tPresent, tCountry, tHost, query, revealTimer, revealTarget, revealAlive,
                 focusedNode, focusHidden, editedInPlace, edits>>

\* User types or clears search query (mv:68-82).
SetQuery ==
  /\ ops < MaxOps
  /\ \E q \in Queries \ {query} :
       /\ ops' = ops + 1
       /\ query' = q
       /\ LET sr == DoApplySearch(q, rPresent, rCountry, rHost, rFlat, rLongTitle) IN
          /\ rMatch' = sr.match
          /\ rFlat' = sr.flat
          /\ rLongTitle' = sr.long
          /\ emptyShown' = sr.empty
  /\ UNCHANGED <<tPresent, tCountry, tHost, tExit, rPresent, rCountry, rHost,
                 expExists, expExpanded, expMarked, activeCountry, stackTitle, needsAttn,
                 revealTimer, revealTarget, revealAlive, focusedNode, focusHidden, editedInPlace, edits>>

\* App calls MullvadPage.Reveal("n2") (mv:284-309).
CallReveal ==
  /\ ops < MaxOps
  /\ rPresent["n2"]
  /\ revealTimer = "none"
  /\ ops' = ops + 1
  /\ LET q1 == IF query # "none" /\ RevealClearsSearch THEN "none" ELSE query
         sr == IF q1 # query
               THEN DoApplySearch(q1, rPresent, rCountry, rHost, rFlat, rLongTitle)
               ELSE [match |-> rMatch, flat |-> rFlat, long |-> rLongTitle, empty |-> emptyShown]
         c  == rCountry["n2"]
         needsExpand == expExists[c] /\ ~sr.flat["n2"] /\ ~expExpanded[c]
     IN
     /\ query' = q1
     /\ rMatch' = sr.match
     /\ rFlat' = sr.flat
     /\ rLongTitle' = sr.long
     /\ emptyShown' = sr.empty
     /\ IF needsExpand /\ RevealExpandsCountry
        THEN /\ expExpanded' = [expExpanded EXCEPT ![c] = TRUE]
             /\ revealTimer' = "timeout"
        ELSE /\ UNCHANGED expExpanded
             /\ revealTimer' = "idle"
     /\ revealTarget' = "n2"
     /\ revealAlive' = TRUE
  /\ UNCHANGED <<tPresent, tCountry, tHost, tExit, rPresent, rCountry, rHost,
                 expExists, expMarked, activeCountry, stackTitle, needsAttn,
                 focusedNode, focusHidden, editedInPlace, edits>>

\* Reveal's TimeoutAdd(300ms) or IdleAdd focus callback fires (mv:305-313).
RevealFocusFires ==
  /\ revealTimer # "none"
  /\ LET n == revealTarget
         samePtr == rPresent[n] /\ revealAlive
         expanded == expExists[rCountry[n]] /\ expExpanded[rCountry[n]]
         visible == samePtr /\ IF query = "none"
                               THEN ~rFlat[n] /\ expanded
                               ELSE ~emptyShown /\ rFlat[n] /\ rMatch[n]
     IN
     /\ revealTimer' = "none"
     /\ revealTarget' = "none"
     /\ revealAlive' = FALSE
     /\ IF (samePtr \/ ~RevealChecksBeforeFocus) /\ (~RevealChecksNotSearching \/ (query = "none" /\ expanded))
        THEN /\ focusedNode' = n
             /\ focusHidden' = (focusHidden \/ ~visible)
        ELSE UNCHANGED <<focusedNode, focusHidden>>
  /\ UNCHANGED <<tPresent, tCountry, tHost, tExit, query, rPresent, rCountry, rFlat,
                 rLongTitle, rMatch, rHost, expExists, expExpanded, expMarked,
                 activeCountry, emptyShown, stackTitle, needsAttn, editedInPlace, ops, edits>>

Next ==
  \/ \E n \in Nodes : ToggleNodePresence(n)
  \/ EditNodeInPlace
  \/ ChangeExitNode
  \/ SetQuery
  \/ CallReveal
  \/ RevealFocusFires

Spec == Init /\ [][Next]_vars

\* ---------------- Properties ----------------

TypeOK ==
  /\ query \in Queries
  /\ tExit \in {"none"} \cup Nodes
  /\ revealTimer \in {"none", "timeout", "idle"}

\* 1. With no search (and no in-place edit), grouped mode matches tailnet truth:
\* rows match tPresent, sit in their country's expander (not flat), short title,
\* expanders exist iff country has nodes, and only exit node's country is marked.
GroupedByCountry ==
  (~editedInPlace /\ query = "none") =>
    /\ \A n \in Nodes :
         /\ rPresent[n] = tPresent[n]
         /\ (rPresent[n] => (rCountry[n] = tCountry[n] /\ ~rFlat[n] /\ ~rLongTitle[n]))
    /\ LET exitC == IF tExit # "none" THEN (IF tPresent[tExit] THEN tCountry[tExit] ELSE "none") ELSE "none" IN
       \A c \in Countries :
         /\ expExists[c] = (\E n \in Nodes : tPresent[n] /\ tCountry[n] = c)
         /\ expMarked[c] = (exitC = c)

\* 2. With a search (and no in-place edit), rows are flattened with long titles
\* and rMatch matches tailnet truth.
SearchListsMatches ==
  (~editedInPlace /\ query # "none") =>
    \A n \in Nodes :
      /\ rPresent[n] = tPresent[n]
      /\ (rPresent[n] => (rFlat[n] /\ rLongTitle[n] /\ rMatch[n] = Matches(tCountry[n], tHost[n], query)))

\* 3. Empty label shown iff searching and no node matches (without in-place edit).
EmptyOnlyWithoutMatches ==
  (~editedInPlace) =>
    emptyShown = (query # "none" /\ ~(\E n \in Nodes : tPresent[n] /\ Matches(tCountry[n], tHost[n], query)))

\* 4. Sidebar stack page title and attention dot follow the Mullvad exit node.
StackPageFollowsExitNode ==
  LET exitC == IF tExit # "none" THEN (IF tPresent[tExit] THEN tCountry[tExit] ELSE "none") ELSE "none" IN
  /\ needsAttn = (exitC # "none")
  /\ stackTitle = IF exitC # "none" THEN exitC ELSE "default"

\* 5. Reveal's focus callback never grabs focus on a hidden/collapsed/filtered-out row.
RevealFocusesVisibleRow == ~focusHidden

\* 6. Same as GroupedByCountry WITH in-place edits allowed (known finding on master).
EditedNodeRegrouped ==
  (query = "none") =>
    /\ \A n \in Nodes :
         /\ rPresent[n] = tPresent[n]
         /\ (rPresent[n] => (rCountry[n] = tCountry[n] /\ ~rFlat[n]))
    /\ \A c \in Countries :
         expExists[c] = (\E n \in Nodes : tPresent[n] /\ tCountry[n] = c)

\* 7. Same as SearchListsMatches + EmptyOnlyWithoutMatches WITH in-place edits (known finding).
EditedNodeResearched ==
  (query # "none") =>
    /\ emptyShown = ~(\E n \in Nodes : tPresent[n] /\ Matches(tCountry[n], tHost[n], query))
    /\ \A n \in Nodes :
         rPresent[n] => (rMatch[n] = Matches(tCountry[n], tHost[n], query))
=============================================================================
