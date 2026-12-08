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

`RUNS` is the number of sequences per test, 500 by default, and takes about 20 seconds. The script sets `TRAYSCALE_MIRROR_RUNS`, which both tests read. It needs `go`, GTK 4, libadwaita, and a display. Without `DISPLAY` or `WAYLAND_DISPLAY`, it runs the tests under `xvfb-run`. The tests need a libadwaita with `AdwViewSwitcherSidebar`. If the system's is older, point puregotk at a newer one as the `drive-trayscale` skill describes. The script fails if a test skips, since that means GTK didn't start.

## Read the result

- `ok` for both packages means every copy matched GTK after every step.
- A failure names the seed, the steps or `Set` calls so far, and the first copy that differs. To replay it, run the test with the same `TRAYSCALE_MIRROR_RUNS`. Sequences are numbered from seed 0, so seed N fails first in any run with more than N sequences.
- A panic after a failure can come from the window's cleanup on the broken state. Fix the reported failure first.

## What it checks

| Check | Harm when broken |
|---|---|
| `List.All` and `Len` give the values sorted and deduplicated by the list's compare function, and the store holds the same items in the same order. | Lists show stale, missing, or doubled rows. |
| A key that stays keeps its store item, and the list box rebuilds rows only for added keys and changed values. | Rows lose focus and scroll position on every update, or show old values. |
| No store item outlives its entry, and none outlive `Unref`. | Memory leaks. |
| `stackOrder` is the stack's pages in order, and those are `sidebarLayout`'s pages. | The sidebar shows the wrong peers or order, and later restacks remove or keep the wrong pages. |
| Each page's section header, and its `stackSections` entry, is the layout's, and `stackPages` holds the page's `AdwViewStackPage`. | Headers stay on the wrong page or vanish. |
| The visible page is in the stack, and the sidebar is attached to it with no hold left. | The window shows a hidden page, or the sidebar stops following the stack. |
| Each peer page's sidebar title, needs-attention dot, icon, page title, exit node row, exit switch, and last seen row match its peer. | A peer shows an old name, icon, or exit node state. |

## Break tests

Each of these edits made the named test fail at the first sequences, and was then reverted:

- Dropping `l.store.ItemsChanged` from `List.Set`: `TestListMirror`, a row shows an old value.
- Dropping `win.PeersStack.Remove(page.Widget())` from `restack`: `TestSidebarMirror`, `stackOrder` differs from the stack.
- Dropping `page.stackPage.SetNeedsAttention(exitNode)` from `PeerPage.updateIPN`: `TestSidebarMirror`, a peer that becomes the exit node while hidden has no needs-attention dot when shown again.

## Not covered

- The self page and the Mullvad page, including `MullvadPage`'s `rowsByPtr`, `locsByPtr`, and `activeCountry`. Driving them needs a status with a self node, which `tsutil.IPNStatus` doesn't let a test outside `tsutil` build.
- User input. The steps change the tailnet and the window's filters, not switches or rows. How preference switches handle toggles is checked by `/verify-switch-sync`.
- Profile switches and the window being recreated.

## Coverage

Sync commit: `6f7003a`

Move the sync commit forward after you confirm, at the new commit, that the steps and checks still reach the code below. The repo squash merges, so after a PR that moved the sync commit merges, set it to the merge commit on `master`.

- `internal/gobj/list.go`: `List`, `NewList`, `Set`, `Len`, `All`, `Unref`, `BindListBox`
- `internal/ui/mainwindow.go`: `updatePeers`, `applyLayout`, `restack`, `addPage`, `removePage`, `restoreVisible`, `applySections`, `holdSidebar`, `viewStackPages`, `SetShowOffline`, `setPeerQuery`, `sidebarLayout`, `sidebarNames`
- `internal/ui/peerpage.go`: `PeerPage.Update`, `updateIPN`, `Bind`
