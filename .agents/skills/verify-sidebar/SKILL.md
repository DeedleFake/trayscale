---
name: verify-sidebar
description: Check MainWindow's sidebar, view stack, page lifecycle, and peer search machine two ways, the generated TestSidebarMirror that compares stackOrder, stackSections, and stackPages with GTK over random tailnet changes, and a Go harness that explores every sequence of peer search input, ShowPage, and the window closing and opening against the real App and MainWindow. Use when a change touches MainWindow's updatePeers, updatePages, applyLayout, restack, addPage, removePage, restoreVisible, applySections, holdSidebar, viewStackPages, SetShowOffline, setPeerQuery, sidebarLayout, sidebarNames, initPeerSearch, OpenPeerSearch, ShowPage, Dispose, or the window's close-request handler and onAppActivate in app.go, or when running /verify-sidebar.
---

# Verify the sidebar

`MainWindow` keeps Go copies of its view stack: `pages` holds every page, `stackOrder` the pages in `PeersStack` in order, `stackSections` each page's sidebar header, and `stackPages` each page's `AdwViewStackPage`. `applyLayout` computes the layout with `sidebarLayout` from the status, `showOffline`, and `peerQuery`, then `restack` and `applySections` change only what differs, with the sidebar detached by `holdSidebar` meanwhile. With a query, the stack holds only the matching peers, ranked. The search button, the search bar, and the search entry follow each other, and `ShowPage` leaves the search when it hides the page it was asked for. Closing the window drops it and `onAppActivate` builds a new one. Two tools check it:

- `TestSidebarMirror` in `internal/ui/mirror_test.go` runs 40 random steps per sequence on a `MainWindow` with six peers: peers join and leave, go on and offline, change hostnames to and from duplicates, gain and lose exit node support, and become the exit node, and the steps toggle hiding offline peers, change the query, and stop and start Tailscale. After each step it compares every copy with GTK.
- The Go harness in `harness/fv_search_test.go` runs the real App with three peers and tries every sequence of the search button, Escape in the search bar, typing in the search entry, the peer search action, `ShowPage` on a peer the search hides, and the window closing and opening, up to the bound. After each step it runs the main loop until it is idle. After a text change it first waits for the entry's delayed search-changed signal, so a loaded machine can't end the step before the query updates.

## Run it

From the repo root:

```bash
.agents/skills/verify-sidebar/scripts/check-sidebar [RUNS]
```

`RUNS` is the number of mirror sequences, 500 by default. It needs Go, GTK 4, libadwaita with `AdwViewSwitcherSidebar`, and a display; without `DISPLAY` or `WAYLAND_DISPLAY` it runs under `xvfb-run`. If the system's libadwaita is older, point puregotk at a newer one as the `drive-trayscale` skill describes. The mirror test takes about 20 seconds and the harness about a minute. `--only TestSidebarMirror` or `--only PROPERTY` runs one. `MAX_DEPTH` sets the harness bound (default 4). Output goes to `out/`.

## What it checks

From `TestSidebarMirror`:

| Check | Harm when broken |
|---|---|
| `stackOrder` is the stack's pages in order, and those are `sidebarLayout`'s pages. | The sidebar shows the wrong peers or order, and later restacks remove or keep the wrong pages. |
| Each page's section header, and its `stackSections` entry, is the layout's, and `stackPages` holds the page's `AdwViewStackPage`. | Headers stay on the wrong page or vanish. |
| The visible page is in the stack, and the sidebar is attached to it with no hold left. | The window shows a hidden page, or the sidebar stops following the stack. |
| Each peer page's sidebar title, needs-attention dot, icon, page title, exit node row, exit switch, and last seen row match its peer. | A peer shows an old name, icon, or exit node state. |

From the harness:

| Property | Plain meaning | Harm when broken |
|---|---|---|
| `ButtonMatchesBar` | The search button is active exactly when the search bar is open. | The button shows search on while it is off, and clicking it does the opposite of what it shows. |
| `ClosedSearchClears` | A closed search bar leaves no text in the entry and no query. | The sidebar stays filtered with no search shown. |
| `QueryMatchesEntry` | `peerQuery` is the entry's text without surrounding spaces. | The sidebar filters by text that isn't in the entry, or a space hides every peer. |
| `StackFollowsQuery` | The stack holds the layout for the current query. | The sidebar shows peers that don't match, or hides ones that do. |
| `ShownPageVisible` | `ShowPage` on a peer's page returns true and leaves the page in the stack and visible, closing a search that hid it. | A notification or a link opens a page the search hides, so nothing seems to happen. |

## Read the result

- `PASS  TestSidebarMirror` means every check held after every step of every sequence. `FAIL  TestSidebarMirror: …` names the seed, the steps so far, and the first copy that differs. Sequences are numbered from seed 0, so seed N fails first in any run with more than N sequences. A panic after a failure can come from the window's cleanup on the broken state, so fix the reported failure first.
- For the harness, `PASS` lists the properties that held after every sequence up to the bound, and `FAIL <property>` gives the shortest sequence of steps that breaks it.
- `TOOL ERROR` means a test skipped, so GTK did not start, or did not build. Read the file it names.
- `covered code changed since sync commit` lists the files below that changed. Recheck the tests against them, then move the sync commit.

## Bounds

The harness explores up to `MAX_DEPTH` steps (default 4) from nine operations on a tailnet of two online peers and one offline one, with no self node. The mirror test's tailnet has six peers. Not covered: the `peer` action group and `PageMenuButton` sensitivity that follow the visible page, since GTK 4 has no call to read a widget's inserted action group; the self page and Mullvad page chrome, which `/verify-page-caches` and `/verify-mullvad-page` check; and the profile drop-down, which `/verify-profile-dropdown` checks. GtkSearchBar clears its connected entry itself before it notifies `search-mode-enabled`, so the handler's own `SetText("")` is redundant and a break that only deletes it fails nothing. `GtkSearchBar` also connects the entry on its own because the template makes it the bar's child, so `closed-keeps-text` disconnects it with `ConnectEntry(NULL)` as well.

## Break tests

```bash
.agents/fv/run-breaks verify-sidebar
```

Each line of `breaks.tsv` changes the real code in a scratch worktree and must make its check fail:

| Break test | Mutation | Must fail |
|---|---|---|
| `restack-keeps-page` | `restack` doesn't remove a page from the stack | `TestSidebarMirror` |
| `no-attention-dot` | `PeerPage.updateIPN` doesn't set the needs-attention dot | `TestSidebarMirror` |
| `hold-never-released` | `holdSidebar`'s release doesn't reattach the sidebar | `TestSidebarMirror` |
| `sections-title-dropped` | `applySections` clears every header | `TestSidebarMirror` |
| `visible-not-restored` | `restoreVisible` does nothing | `TestSidebarMirror` |
| `no-button-sync` | the search bar doesn't update the button | `ButtonMatchesBar` |
| `closed-keeps-text` | `initPeerSearch` disconnects the entry from the search bar and the close handler no longer clears it, so neither GTK nor the handler empties the entry on close | `ClosedSearchClears` |
| `query-untrimmed` | `setPeerQuery` doesn't trim spaces | `QueryMatchesEntry` |
| `show-keeps-search` | `ShowPage` doesn't leave the search for a hidden page | `ShownPageVisible` |
| `query-no-layout` | a new query doesn't call `applyLayout` | `StackFollowsQuery` |

## Findings

None.

## Keep it in step

Sync commit: `def02eb`

Move the sync commit only after you confirm, at the new commit, that the mirror test's steps and the harness still reach the code below. The script lists covered files changed since the sync commit. The repo squash merges, so after a PR that moved the sync commit merges, set it to the merge commit on `master`.

- `internal/ui/mainwindow.go`: `NewMainWindow`, `initPeerSearch`, `OpenPeerSearch`, `ShowPage`, `holdSidebar`, `addPage`, `removePage`, `Dispose`, `updatePeers`, `updatePages`, `applyLayout`, `restack`, `restoreVisible`, `applySections`, `viewStackPages`, `SetShowOffline`, `setPeerQuery`, `sidebarLayout`, `sidebarNames`
- `internal/ui/mainwindow.ui`: `PeerSearchButton`, `PeerSearchBar`, `PeerSearchEntry`, `PeersStack`, `PeersSidebar`
- `internal/ui/peerpage.go`: `PeerPage.Update`, `updateIPN`, `Bind`
- `internal/ui/app.go`: `onAppActivate` and the window's close-request handler
- `internal/ui/mirror_test.go`: `TestSidebarMirror`
