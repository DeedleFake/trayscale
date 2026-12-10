---
name: verify-mullvad-page
description: Check the Mullvad exit node page's machine, MullvadPage's grouped and flat search modes, its mark-and-sweep Update of node rows and country expanders, the current exit node's country and sidebar title, and Reveal with its expander delay, with a Go harness that explores every sequence of node changes, exit node changes, searches, and Reveal calls against the real page in a shown window and reads its rows back from GTK. Use when a change touches internal/ui/mullvadpage.go or mullvadpage.ui, setQuery, listRowVisible, compareListRows, Update, applySearch, Reveal, searchNode, setNodeTitle, setNodeFlat, removeNodeRow, moveNodeRow, removeEmptyLocation, getLocationRow, getExitNodeRow, splitCityState, mullvadSearchFields, internal/peersearch, or setSortFunc and setFilterFunc in widgets.go, or when running /verify-mullvad-page.
---

# Verify the Mullvad page

`MullvadPage` lists Mullvad exit nodes two ways. With no search, each country has an `AdwExpanderRow`, titled by country and sorted by title, holding that country's nodes titled by city and sorted by state, city, and hostname. With a search, `applySearch` scores each node with `peersearch`, moves the matching rows out of their expanders into the top-level list (`setNodeFlat`), retitles them with the long location name, and the list's filter and sort show only matches, best first. With no match, the list hides and the empty label shows. `Update` marks each Mullvad peer with the update's generation, adds rows for new ones, moves a row whose node changed country to that country's expander (`moveNodeRow`), searches an edited node again (`searchNode`), sweeps rows that weren't seen, drops a country's expander with its last node, marks the exit node's country, and sets the sidebar title and attention dot. `Reveal` clears the search, expands the node's country, and focuses the row once the expander's reveal animation has had `expanderRevealDelay`.

The harness in `harness/fv_mullvad_test.go` builds the real page with `NewMullvadPage`, binds it to an `AdwViewStack` in a shown `GtkWindow`, and runs every sequence of steps from a tailnet of three nodes in two countries. Node changes go through `Update` with a status like tailscaled's, searches are typed into the page's own `SearchEntry`, and Reveal is called as the window's exit node links call it. After each step it runs the main loop and reads what GTK shows: the top-level rows that pass the filter, in order, each expander's rows, titles and subtitles, the empty label, the stack page's title and attention dot, and the window's focus. `harness/pkg/internal/tsutil/fv_mullvad_self.go` gives the status a self node with the `mullvad` capability, which `tsutil` doesn't export. The harness sets the search entry's delay to zero; the page doesn't depend on it.

## Run it

From the repo root:

```bash
.agents/skills/verify-mullvad-page/scripts/check-mullvad-page
```

It needs Go, GTK 4, libadwaita, and a display; without one it runs under `xvfb-run`. It takes about 2.5 minutes. `--only PROPERTY` checks one property and stops at its first failure. `MAX_DEPTH` sets the bound (default 3; 4 takes about 10 minutes). Output goes to `out/`.

## What it checks

| Property | Plain meaning | Harm when broken |
|---|---|---|
| `GroupedByCountry` | With no search, the list shows one expander per country with nodes, in title order, only the exit node's country marked as current, and each holds exactly its country's nodes, titled by city with the hostname under it. The US pair is in the literal order Chicago, IL then New York, NY. | A node is missing, listed twice or under the wrong country, an empty country stays, or New York is listed before Chicago. |
| `SearchListsMatches` | With a search, the list shows exactly the matching nodes, best match first, each with its long location name. | Results miss a match, show a non-match, or can't be told apart. |
| `EmptyOnlyWithoutMatches` | The empty label shows, and the list hides, exactly when a search matches nothing. | A blank page, or "no results" over results. |
| `StackPageFollowsExitNode` | The sidebar entry shows the exit node's location and an attention dot while a Mullvad exit node is in use, and the plain title otherwise. | The sidebar points at the wrong exit node, or hides that one is on. |
| `RevealShowsNode` | After `Reveal` and its delay, the search is cleared, the node's country is expanded, and the node's row has focus. | Following an exit node link opens the page without showing the node. |
| `EditedNodeRegrouped` | `GroupedByCountry`, in states where a node's location or hostname changed in place. | A node that moved stays under its old country, or out of order in its city. |
| `EditedNodeResearched` | `SearchListsMatches` and `EmptyOnlyWithoutMatches`, in those states. | A search keeps showing a node that no longer matches, or misses one that now does. |

The checks of a state with an in-place edit go under the last two names, so that a break in `Update`'s edit branch names that branch.

## Read the result

- `PASS` lists the properties that held after every sequence of steps up to the bound.
- `FAIL <property>` is a new break. The lines under it are the shortest sequence of steps that breaks it.
- `KNOWN FINDING still present` and `FIXED? <property> now passes` apply to entries in `fvMullvadKnown`, which is empty. Add a finding there and under Findings only after confirming it in the code.
- `TOOL ERROR` means the harness skipped, so GTK did not start, or did not build. Read `out/harness/run.out`.
- `covered code changed since sync commit` lists the files below that changed. Recheck the harness against them, then move the sync commit.

## Bounds

Up to `MAX_DEPTH` steps (default 3) from 13 operations on nodes n1 (New York, NY), n2 (Chicago, IL), and n3 (Berlin): each node leaving or coming back, n1's hostname changing, n2 moving to Frankfurt and back, the exit node becoming n1, n3, or none, searches for `usa`, `301`, and `zzz`, clearing the search, and revealing n2. The expected search scores come from `peersearch.ScoreFields` over `mullvadSearchFields`, so the check covers which rows show and in what order, not the scoring itself. City order inside a country is a literal list for one fixture, Chicago, IL then New York, NY, for the nodes that still have those cities. The harness does not call `splitCityState`. Any other group is checked as the set of id, city, and hostname. The node switches' sync is `/verify-switch-sync`'s, and the page's place in the window is `/verify-sidebar`'s. Disposal is covered by the leak tests in `leak_test.go`.

## Break tests

```bash
.agents/fv/run-breaks verify-mullvad-page
```

Each line of `breaks.tsv` changes the real code in a scratch worktree and must make its property fail:

| Break test | Mutation | Must fail |
|---|---|---|
| `no-sweep` | `Update` doesn't remove rows it didn't see | `GroupedByCountry` |
| `empty-country-kept` | `removeNodeRow` doesn't remove a country's last expander from the list | `GroupedByCountry` |
| `old-country-still-marked` | `Update` doesn't clear the old country's subtitle | `GroupedByCountry` |
| `never-flat` | `setNodeFlat` never moves rows | `SearchListsMatches` |
| `short-search-title` | `setNodeTitle` uses the city while searching | `SearchListsMatches` |
| `empty-never-shown` | `applySearch` never shows the empty label | `EmptyOnlyWithoutMatches` |
| `stack-title-stale` | `Update` doesn't set the stack page's title | `StackPageFollowsExitNode` |
| `reveal-keeps-search` | `Reveal` doesn't clear the search | `RevealShowsNode` |
| `reveal-no-expand` | `Reveal` doesn't expand the country | `RevealShowsNode` |
| `edit-not-moved` | `Update` doesn't call `moveNodeRow` for a node that changed country | `EditedNodeRegrouped` |
| `edit-not-researched` | `Update` doesn't call `searchNode` for an edited node | `EditedNodeResearched` |

## Findings

None. The two earlier findings, a node that moved country staying under the old one and a search not seeing a node's new hostname or location, came from `Update`'s edit branch. It now moves the row with `moveNodeRow`, searches the node again with `searchNode`, and calls `Changed` on the row so its list box sorts and filters it again. If the node's match changed, `Update` reruns `applySearch`, which also shows or hides the empty label and refilters the list after a search that had matched nothing.

## Keep it in step

Sync commit: `def02eb`

Move the sync commit only after you confirm, at the new commit, that the harness still describes the code below. The script lists covered files changed since the sync commit. The repo squash merges, so after a PR that moved the sync commit merges, set it to the merge commit on `master`.

- `internal/ui/mullvadpage.go`: `MullvadPage`, `NewMullvadPage`, `setQuery`, `searching`, `listRowVisible`, `compareListRows`, `expanderTitle`, `Bind`, `Update`, `applySearch`, `searchNode`, `Reveal`, `setNodeTitle`, `setNodeFlat`, `removeNodeRow`, `moveNodeRow`, `removeEmptyLocation`, `countryHasNodes`, `mullvadSearchFields`, `getLocationRow`, `getExitNodeRow`, `mullvadLongLocationName`, `mullvadLocationName`, `splitCityState`
- `internal/ui/mullvadpage.ui`: the page template
- `internal/ui/widgets.go`: `setSortFunc`, `setFilterFunc`
- `internal/peersearch/peersearch.go`: `ScoreFields`
