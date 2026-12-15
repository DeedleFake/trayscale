---
name: verify-mullvad-page
description: Check the Mullvad exit node page's machine, MullvadPage's grouped and flat search modes, its mark-and-sweep Update of node rows and country expanders, the current exit node's country and sidebar title, and Reveal with its expander delay, with a Go harness that explores every sequence of node changes, exit node changes, searches, and Reveal calls against the real page in a shown window and reads its rows back from GTK. Use when a change touches internal/ui/mullvadpage.go or mullvadpage.ui, setQuery, listRowVisible, compareListRows, Update, applySearch, Reveal, setNodeTitle, setNodeFlat, removeNodeRow, getLocationRow, getExitNodeRow, splitCityState, mullvadSearchFields, internal/peersearch, or setSortFunc and setFilterFunc in widgets.go, or when running /verify-mullvad-page.
---

# Verify the Mullvad page

`MullvadPage` lists Mullvad exit nodes two ways. With no search, each country has an `AdwExpanderRow`, titled by country and sorted by title, holding that country's nodes titled by city and sorted by state, city, and hostname. With a search, `applySearch` scores each node with `peersearch`, moves the matching rows out of their expanders into the top-level list (`setNodeFlat`), retitles them with the long location name, and the list's filter and sort show only matches, best first. With no match, the list hides and the empty label shows. `Update` marks each Mullvad peer with the update's generation, adds rows for new ones, sweeps rows that weren't seen, drops a country's expander with its last node, marks the exit node's country, and sets the sidebar title and attention dot. `Reveal` clears the search, expands the node's country, and focuses the row once the expander's reveal animation has had `expanderRevealDelay`.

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
| `EditedNodeRegrouped` | `GroupedByCountry`, in states where a node's location or hostname changed in place. | See Findings. |
| `EditedNodeResearched` | `SearchListsMatches` and `EmptyOnlyWithoutMatches`, in those states. | See Findings. |

The checks of a state with an in-place edit go under the last two names, so that the main properties keep catching other breaks while the findings stand.

## Read the result

- `PASS` lists the properties that held after every sequence of steps up to the bound.
- `FAIL <property>` is a new break. The lines under it are the shortest sequence of steps that breaks it.
- `KNOWN FINDING still present` is expected for the findings below. The check exits 0 when only they fail.
- `FIXED? <property> now passes` means a finding is gone. Confirm the fix with a test, then remove it here and from `fvMullvadKnown`. The check exits 1 until you do.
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

## Findings

Both come from the same branch of `Update`: when a node already has a row and its `NodeView` changed, `Update` updates `row.peer`, the sort keys, the title, and the subtitle, but not `row.country`, and it doesn't set `nodesChanged`, so `applySearch` doesn't run. Mullvad rarely changes a node's hostname or location in place, so the harm is small.

**A node that moves country stays under the old one** (`EditedNodeRegrouped`). The harness's shortest path is n2 moving from Chicago to Frankfurt: the row keeps its place in the USA expander with the title Frankfurt, Germany's expander doesn't list it, and if it was the last node of its old country, that expander stays. The sort in the expander isn't invalidated either, so a changed hostname can leave a row out of order among nodes in the same city.

**A search doesn't see a node's new hostname or location** (`EditedNodeResearched`). Searching for `usa` and then n2 moving to Frankfurt leaves n2 in the results, since its `match` and `score` are from before the move. Changing n1's hostname to one containing `301` while searching for `301` leaves the empty label up. Typing again reruns the search and fixes it.

## Keep it in step

Sync commit: `9519976`

Move the sync commit only after you confirm, at the new commit, that the harness still describes the code below. The script lists covered files changed since the sync commit. The repo squash merges, so after a PR that moved the sync commit merges, set it to the merge commit on `master`.

- `internal/ui/mullvadpage.go`: `MullvadPage`, `NewMullvadPage`, `setQuery`, `searching`, `listRowVisible`, `compareListRows`, `expanderTitle`, `Bind`, `Update`, `applySearch`, `Reveal`, `setNodeTitle`, `setNodeFlat`, `removeNodeRow`, `countryHasNodes`, `mullvadSearchFields`, `getLocationRow`, `getExitNodeRow`, `mullvadLongLocationName`, `mullvadLocationName`, `splitCityState`
- `internal/ui/mullvadpage.ui`: the page template
- `internal/ui/widgets.go`: `setSortFunc`, `setFilterFunc`
- `internal/peersearch/peersearch.go`: `ScoreFields`
