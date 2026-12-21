---
name: verify-mullvad-page
description: Model-check the Mullvad exit node page's state machine — grouped country expanders vs flat search reparenting, mark-and-sweep Update of node rows and empty country removal, activeCountry exit marker and sidebar chrome, in-place peer edits, and Reveal with its 300ms expander animation focus timer — using a TLA+ model whose guard constants are read from the code. Use when a change touches internal/ui/mullvadpage.go or internal/ui/mullvadpage.ui, or when running /verify-mullvad-page.
---

# Verify Mullvad page

The model in `model/MullvadPage.tla` checks `MullvadPage` (`internal/ui/mullvadpage.go`): 3 Mullvad exit nodes (`n1`, `n2`, `n3`) across 2 countries (`US`, `DE`) undergoing tailnet joins/leaves, in-place `NodeView` hostname/country edits, exit-node changes, search queries (`"none"`, `"usa"`, `"host301"`, `"zzz"`), and `Reveal("n2")` with its 300ms `TimeoutAdd` / `IdleAdd` delayed focus callback. TLC explores every interleaving within the bounds.

## Run it

From the repo root:

```bash
.agents/skills/verify-mullvad-page/scripts/check-mullvad-page
```

It needs Java 11 or newer, `perl`, and `curl`. The first run downloads `tla2tools.jar` 1.7.4 to `~/.cache/trayscale/` and checks its sha256. Set `TLA2TOOLS_JAR` to use another copy. A full run takes about 10 seconds. Use `--only <property>` to check one property alone, ignoring known findings.

Output and counterexamples go to `.agents/skills/verify-mullvad-page/out/`.

## What it checks

| Property | Plain meaning | Harm when broken |
|---|---|---|
| `GroupedByCountry` | Without search (and without in-place edits), every present node sits inside its country's expander (not flat, short city title), empty country expanders are removed, and only the active exit node's country has the subtitle marker. | Nodes appear under the wrong country, empty country rows linger, or two countries show "Current exit node location". |
| `SearchListsMatches` | While searching (without in-place edits), present nodes are flattened into `LocationList` with long titles and match status matching tailnet truth. | Search results stay buried inside collapsed country expanders or show short city names without country context. |
| `EmptyOnlyWithoutMatches` | `EmptyLabel` is visible iff searching and no present node matches. | The page shows a blank list or falsely shows "No matching exit nodes". |
| `StackPageFollowsExitNode` | The sidebar stack page's title and needs-attention dot reflect the active Mullvad exit node (or default when none). | Sidebar shows a stale country name or attention dot after switching away from Mullvad. |
| `RevealFocusesVisibleRow` | `Reveal`'s delayed `GrabFocus()` callback only focuses a row that is currently visible (still alive, not hidden/filtered out by a search started during the 300ms delay). | Typing a search immediately after clicking "Show exit node" has focus stolen or focused on an unmapped/filtered row 300ms later. |
| `EditedNodeRegrouped` | If an existing Mullvad node's country changes in place in `Update`, its row moves to the new country's expander and empties the old one if needed. | A relocated node stays stuck under its old country expander until restart. |
| `EditedNodeResearched` | If an existing Mullvad node's hostname or country changes in place while searching, `applySearch` re-evaluates its match and empty state. | Search results remain stale after a peer metadata update. |

## Read the result

- `PASS` lists properties that held in every reachable state.
- `FAIL <property>` means a new break; open the `.out` file for the shortest counterexample trace.
- `KNOWN FINDING still present` is expected for the 3 findings below, each paired with a passing control check with its fix constant set to `TRUE`.
- `FIXED? <property>` means a known finding now passes; confirm with a test, then remove it from `KNOWN_FINDINGS` and Findings below.

Read every result with the `/statechart` skill to turn a violation into its shortest path in plain words or inspect the reachable state graph.

## Real bug or modeling error

The script prints `code facts` first, extracted by regexes in `scripts/check-mullvad-page`:

| Constant | TRUE when the code has | Property that fails without it |
|---|---|---|
| `UpdateSweepsMissing` | `Update` deletes `exitNodes` entries whose `seen != gen` via `removeNodeRow` | `GroupedByCountry`, `SearchListsMatches` |
| `RemoveDropsEmptyCountry` | `removeNodeRow` removes the country expander when `countryHasNodes` is false | `GroupedByCountry` |
| `UpdateClearsOldCountry` | `Update` clears the subtitle on the previous `activeCountry` expander | `GroupedByCountry` |
| `UpdateMovesEditedCountry` | `Update`'s `else if row.peer != peer` branch updates `row.country` and moves the row (currently `FALSE` on `master`) | `EditedNodeRegrouped` |
| `UpdateResearchesEdited` | `Update`'s `else if row.peer != peer` branch sets `nodesChanged = true` (currently `FALSE` on `master`) | `EditedNodeResearched` |
| `ApplySearchFlattens` | `applySearch` calls `setNodeFlat(node, searching)` to reparent rows between `LocationList` and country expanders | `GroupedByCountry`, `SearchListsMatches` |
| `ApplySearchLongTitle` | `setNodeTitle` uses `mullvadLongLocationName` when searching | `GroupedByCountry`, `SearchListsMatches` |
| `ApplySearchShowsEmpty` | `applySearch` toggles `LocationList` and `EmptyLabel` when `searching && !anyMatch` | `EmptyOnlyWithoutMatches` |
| `UpdateSetsStackChrome` | `Update` updates `stackTitle` and `needsAttention` on `stackPage` | `StackPageFollowsExitNode` |
| `RevealClearsSearch` | `Reveal` clears `SearchEntry` and `query` when `page.searching()` | `RevealFocusesVisibleRow` |
| `RevealExpandsCountry` | `Reveal` expands a collapsed country expander and schedules `TimeoutAdd(expanderRevealDelay, focus)` | `RevealFocusesVisibleRow` |
| `RevealChecksBeforeFocus` | `Reveal`'s focus callback checks `page.exitNodes[id] == node` before `GrabFocus()` | `RevealFocusesVisibleRow` |
| `RevealChecksNotSearching` | `Reveal`'s focus callback checks `!page.searching()` before `GrabFocus()` (currently `FALSE` on `master`) | `RevealFocusesVisibleRow` |

## Where the model comes from

| Model action | Code |
|---|---|
| `ToggleNodePresence`, `EditNodeInPlace`, `ChangeExitNode` | `MullvadPage.Update` (`internal/ui/mullvadpage.go:146-245`), `removeNodeRow` (`mv:344-365`) |
| `SetQuery` | `SearchEntry` `search-changed` -> `setQuery` -> `applySearch` (`mv:68-82, 247-276`) |
| `CallReveal`, `RevealFocusFires` | `MullvadPage.Reveal` (`mv:284-309`) |

## Bounds and assumptions

- 3 nodes (`n1`, `n2`, `n3`), 2 countries (`US`, `DE`), 4 queries, up to 4 operations (`MaxOps = 4`) and 1 in-place edit (`MaxEdits = 1`).
- `revealAlive` tracks exact Go pointer identity (`page.exitNodes[id] == node`), so removing and re-adding `"n2"` allocates a new row pointer and prevents a stale timer from focusing the new row.
- User manually collapsing a country expander during the 300ms reveal animation is not modeled.

## Findings

1. **`EditedNodeRegrouped` (known finding):** In `MullvadPage.Update` (`internal/ui/mullvadpage.go:183-194`), when an existing Mullvad node arrives with a changed `NodeView` (`else if row.peer != peer`), it updates `row.peer`, title, and subtitle, but never checks whether `Location().CountryCode()` changed and never moves the row to the new country's expander.
2. **`EditedNodeResearched` (known finding):** The same `else if row.peer != peer` branch (`mv:183-194`) does not set `nodesChanged = true`, so if the user is actively searching when a node's hostname or location changes, `applySearch()` is skipped and the node's match visibility and `EmptyLabel` remain stale.
3. **`RevealFocusesVisibleRow` (known finding):** `MullvadPage.Reveal` (`mv:293-304`) schedules a 300ms `TimeoutAdd` whose callback checks only `if page.exitNodes[id] == node`. If the user types a non-matching search query during that 300ms animation, `focus` still calls `node.row.GrabFocus()` on a filtered-out/hidden row (or steals focus from `SearchEntry`).

## Coverage

Sync commit: `5f34a54`

- `internal/ui/mullvadpage.go`: `setQuery`, `Update`, `applySearch`, `Reveal`, `setNodeTitle`, `setNodeFlat`, `removeNodeRow`, `getLocationRow`, `getExitNodeRow`
- `internal/ui/mullvadpage.ui`
