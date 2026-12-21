---
name: verify-ui-mirrors
description: Run Trayscale's generated mirror tests, which check that the Go copies of GTK state stay equal to GTK over random sequences of updates. gobj.List's entries must match its GListStore, and MainWindow's stackOrder, stackSections, and stackPages must match PeersStack, the sidebar layout, and each peer page's chrome. Use when a change touches gobj.List.Set, Unref, or BindListBox, MainWindow's updatePeers, applyLayout, restack, addPage, removePage, applySections, holdSidebar, or sidebarLayout, PeerPage's update caching or Bind, or when running /verify-ui-mirrors.
---

# Verify UI mirrors

Trayscale keeps Go copies of some GTK state so that an update can skip work when nothing changed. `gobj.List` keeps `entries` beside its `GListStore`. `MainWindow` keeps `stackOrder`, `stackSections`, and `stackPages` beside `PeersStack`. A peer page caches what it last showed. If a copy drifts from GTK, the next update skips or misplaces work: rows show old values, the sidebar shows peers in the wrong order or under the wrong header, or a page keeps an old title or icon.

Two tests run random sequences of updates and compare every copy with GTK after each step:

- `TestListMirror` in `internal/gobj/list_mirror_test.go` runs 30 random `List.Set` calls per sequence, with duplicate keys, changed values, and empty lists, on a list bound to a `GtkListBox`.
- `TestSidebarMirror` in `internal/ui/mirror_test.go` runs 40 random steps per sequence on a `MainWindow` with six peers. Peers join and leave, go on and offline, change hostnames to and from duplicates, gain and lose exit node support, and become the exit node. The steps also toggle hiding offline peers, change the peer search, and stop and start Tailscale.

`go test ./...` runs both with few sequences. This skill runs many more.

## Run it

From the repo root:

```bash
.agents/skills/verify-ui-mirrors/scripts/check-ui-mirrors [RUNS]
```

This runs both:
1. The TLA+ model `model/UIMirrors.tla` (~7 seconds, requires Java 11+, `perl`, `curl`), checking `MainWindow` sidebar/search/`ShowPage`/`holdSidebar`/action-group/dispose (`sidebar`), `gobj.List` sorted mirror & item-finalize lifecycle (`list`), and the local single-call state machines `listmodels.UpdateStrings`, `locale.SanitizeEnvironment`, and `metadata.ReleaseNotes` (`local`). Pass `--model-only` (or `--only <property>`) to run the TLA+ model without GTK.
2. The generated GTK mirror tests (`TestListMirror` and `TestSidebarMirror`), `RUNS` sequences per test (500 by default, ~20 seconds). They need `go`, GTK 4, libadwaita with `AdwViewSwitcherSidebar`, and a display (or `xvfb-run`).

Read every TLA+ result with the `/statechart` skill to turn a violation into its shortest path in plain words or inspect the reachable state graph.

## Read the result

- For the TLA+ model: `PASS` lists properties holding in every reachable state; `KNOWN FINDING still present` marks `ReleaseNotesOnlyFromReleaseDesc` below (paired with passing control `ReleaseDescClearedOnEnd=TRUE`); `FAIL` points to the counterexample `.out` file in `.agents/skills/verify-ui-mirrors/out/`.
- For the Go mirror tests: `ok` for both packages means every copy matched GTK after every step. A failure names the seed, the steps or `Set` calls so far, and the first copy that differs.

## What it checks

| Check | Harm when broken |
|---|---|
| `SidebarMatchesLayout`, `ShowPageRevealsTarget`, `ActionsMatchVisible`, `SidebarRefsClean` (`UIMirrors.tla` `sidebar`) | Peer search bar/button/query drift, `ShowPage` fails while searching, `holdSidebar` leaves sidebar detached, `"peer"` action group lags visible page, or `Dispose` leaks page/stack refs. |
| `ListMatchesStoreAndRows`, `ListNoItemLeak` (`UIMirrors.tla` `list`) & `TestListMirror` | `gobj.List` shows stale, missing, or doubled rows, loses item identity, or leaks `items.values` entries. |
| `UpdateStringsCorrect`, `SanitizeLocaleCorrect`, `ReleaseNotesOnlyFromReleaseDesc` (`UIMirrors.tla` `local`) | `UpdateStrings` drops or duplicates strings; `SanitizeEnvironment` leaves an unsupported libc locale or drops user language; `ReleaseNotes` leaks raw XML tags into the About dialog. |
| `TestSidebarMirror` | `stackOrder`, `stackSections`, `stackPages`, visible page, and `PeerPage` chrome drift from GTK over random tailnet updates. |

## Break tests

Each of these edits made the named check fail, and was then reverted:

- Dropping `l.store.ItemsChanged` from `List.Set`: `TestListMirror` & `ListMatchesStoreAndRows`, a row shows an old value.
- Dropping `win.PeersStack.Remove(page.Widget())` from `restack`: `TestSidebarMirror` & `SidebarMatchesLayout`, `stackOrder` differs from the stack.
- Dropping `page.stackPage.SetNeedsAttention(exitNode)` from `PeerPage.updateIPN`: `TestSidebarMirror` & `/verify-page-caches`, a peer that becomes the exit node while hidden has no needs-attention dot when shown again.

## Findings

1. **`ReleaseNotesOnlyFromReleaseDesc` (known finding, `UIMirrors.tla` `local`):** In `metadata.ReleaseNotes()` (`internal/metadata/metadata.go:58-65`), encountering the top-level `<component><description>` sets `description = true`, and its closing `</description>` does **not** reset `description = false` because `release == ""` skips `if release != "" && t.Name.Local == "description"`. When the first `<release>` later opens, `description` is already `true`, so any child element before the release's `<description>` (such as `<url type="details">` or `<issues>`, or a release lacking `<description>`) is written verbatim into the release-notes buffer. The control run with `ReleaseDescClearedOnEnd=TRUE` passes.

## Coverage

Sync commit: `5f34a54`

Move the sync commit forward after you confirm, at the new commit, that the models, code facts, and tests still reach the code below. The repo squash merges, so after a PR that moved the sync commit merges, set it to the merge commit on `master`.

- `internal/gobj/list.go`: `List`, `NewList`, `Set`, `Len`, `All`, `Unref`, `BindListBox`
- `internal/ui/mainwindow.go`: `initPeerSearch`, `OpenPeerSearch`, `ShowPage`, `updatePeers`, `applyLayout`, `restack`, `addPage`, `removePage`, `restoreVisible`, `applySections`, `holdSidebar`, `viewStackPages`, `SetShowOffline`, `setPeerQuery`, `sidebarLayout`, `sidebarNames`, `Dispose`, `visible-child-name` handler
- `internal/ui/peerpage.go`: `PeerPage.Update`, `updateIPN`, `Bind`
- `internal/listmodels/listmodels.go`: `UpdateStrings`
- `internal/locale/locale.go`: `SanitizeEnvironment`
- `internal/metadata/metadata.go`: `ReleaseNotes`, `tokens`, `writeToken`
