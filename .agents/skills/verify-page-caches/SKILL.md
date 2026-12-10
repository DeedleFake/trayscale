---
name: verify-page-caches
description: Check the change caches in SelfPage and PeerPage, the per-page records that let UpdateIPN, UpdateFiles, updateIPN, and updateEngine skip widgets whose data didn't change, and Bind's replay of the cached title, icon, attention dot, and badge onto a new sidebar entry, with a Go harness that explores every sequence of tailnet, preference, exit node, file, traffic, and restack changes and after each one compares every widget of the long-lived pages with pages built fresh from the same statuses. Use when a change touches internal/ui/selfpage.go, selfpage.ui, peerpage.go, peerpage.ui, their cache structs or Bind, peerIconNames, peerName, updateExitNodeRow, or applyIncomingBadge, or when running /verify-page-caches.
---

# Verify the page caches

`SelfPage` and `PeerPage` live as long as their node stays in the netmap and get every status tailscaled sends. To keep updates cheap, each remembers what it last showed (`selfIPNCache`, `peerIPNCache`, `peerEngineCache`, `iconNames`) and skips a widget whose input didn't change. `PeerPage.updateIPN` returns early when the node view, file target state, and exit node state are all unchanged. When `MainWindow` restacks the sidebar, `Bind` gets a new `AdwViewStackPage` and replays the cached title, icon, attention dot, and file badge onto it.

A cache is right when the page it leaves behind is the page a fresh one would show. That is the oracle here: after each step, the harness builds a new `SelfPage` and `PeerPage` from the same latest statuses, the way `MainWindow` adds a page, and compares every widget under each page (type, visibility, sensitivity, label, title, subtitle, switch state, and icon), the send file action, and each sidebar entry's title, icon, attention dot, and badge.

The harness in `harness/fv_pages_test.go` holds a tailnet of this machine, one peer, and one Mullvad node, and sends statuses like tailscaled's: a changed node or preferences, and an unchanged resend, each get a new view, as they do from a new netmap. `harness/pkg/internal/tsutil/fv_pages_self.go` gives the status a self node, which `tsutil` doesn't export.

## Run it

From the repo root:

```bash
.agents/skills/verify-page-caches/scripts/check-page-caches
```

It needs Go, GTK 4, libadwaita, and a display; without one it runs under `xvfb-run`. `--only PROPERTY` checks one property and stops at its first failure. `MAX_DEPTH` sets the bound (default 3, about 6 minutes and 896 distinct states; 2 takes about 30 seconds). Output goes to `out/`.

## What it checks

| Property | Plain meaning | Harm when broken |
|---|---|---|
| `SelfPageMatchesFresh` | Every widget of this machine's page shows what a fresh page would: name, addresses, preference switches, advertised routes, exit node row, and waiting files. | A setting or the exit node shows a stale value until the window is reopened. |
| `SelfStackPageMatchesFresh` | This machine's sidebar entry has the title, icon, and file badge a fresh one would, including after a restack. | The sidebar shows the old name or loses the waiting file count. |
| `PeerPageMatchesFresh` | Every widget of the peer's page, and whether Send File is enabled, matches a fresh page: name, addresses, online state and last seen time, routes, exit node switch, and traffic. | A peer looks online when it isn't, offers files when it can't take them, or shows old traffic. |
| `PeerStackPageMatchesFresh` | The peer's sidebar entry has the title, icon, and attention dot a fresh one would, including after a restack. | The sidebar hides that the peer is the exit node, or shows the wrong state icon. |

## Read the result

- `PASS` lists the properties that held after every sequence of steps up to the bound.
- `FAIL <property>` is a new break. The lines under it are the first widget that differs and the shortest sequence of steps that gets there.
- `KNOWN FINDING still present` is expected for findings in `fvPagesKnown`. There are none now.
- `TOOL ERROR` means the harness skipped, so GTK did not start, or did not build. Read `out/harness/run.out`.
- `covered code changed since sync commit` lists the files below that changed. Recheck the harness against them, then move the sync commit.

## Bounds

Up to `MAX_DEPTH` steps (default 3) from 24 operations: the peer going offline or online, its hostname changing, its last seen time changing while offline, it starting or stopping offering to be an exit node, taking files, or routing a subnet, an unchanged resend of the peer or of this machine, traffic to the peer changing, this machine's hostname changing, each of the five preferences on this page toggling (advertise exit node, allow LAN access, accept routes, use Tailscale DNS, an advertised subnet), the exit node becoming the peer, a Mullvad node, an IP, automatic, one not in the netmap, or off, a file arriving, the waiting files being taken, and a restack.

Not covered here: latencies from `setLatencies` come from pings the app starts, not from a status. What the switches do when flipped, and their sync with tailscaled, is `/verify-switch-sync`'s and `/verify-switch-hold`'s. Which pages exist and their order in the sidebar is `/verify-sidebar`'s. The exit node row's list is `/verify-exit-node-selection`'s, and the Mullvad page is `/verify-mullvad-page`'s.

## Break tests

```bash
.agents/fv/run-breaks verify-page-caches
```

Each line of `breaks.tsv` changes the real code in a scratch worktree and must make its property fail:

| Break test | Mutation | Must fail |
|---|---|---|
| `self-hostname-cached` | `UpdateIPN` sets the page title only once | `SelfPageMatchesFresh` |
| `self-prefs-cached` | `UpdateIPN` treats preferences as unchanged after the first status | `SelfPageMatchesFresh` |
| `exit-subtitle-cached` | `updateExitNodeRow` sets the subtitle only once | `SelfPageMatchesFresh` |
| `self-bind-no-title` | `SelfPage.Bind` doesn't replay the title | `SelfStackPageMatchesFresh` |
| `self-bind-no-badge` | `SelfPage.Bind` doesn't replay the file badge | `SelfStackPageMatchesFresh` |
| `peer-skip-ignores-files` | `updateIPN`'s early return ignores the file target state | `PeerPageMatchesFresh` |
| `peer-online-cached` | `updateIPN` reads the online and exit node option state only once | `PeerPageMatchesFresh` |
| `peer-last-seen-cached` | `updateIPN` sets the last seen time only once | `PeerPageMatchesFresh` |
| `peer-rx-cached` | `updateEngine` sets received bytes only once | `PeerPageMatchesFresh` |
| `peer-bind-no-attention` | `PeerPage.Bind` doesn't replay the attention dot | `PeerStackPageMatchesFresh` |
| `peer-bind-no-icon` | `PeerPage.Bind` doesn't replay the icon | `PeerStackPageMatchesFresh` |

## Keep it in step

Sync commit: `9519976`

Move the sync commit only after you confirm, at the new commit, that the harness still describes the code below. The script lists covered files changed since the sync commit. The repo squash merges, so after a PR that moved the sync commit merges, set it to the merge commit on `master`.

- `internal/ui/selfpage.go`: `SelfPage`, `selfIPNCache`, `NewSelfPage`, `init`, `routeRow`, `fileRow`, `Bind`, `Update`, `UpdateIPN`, `UpdateFiles`, `applyIncomingBadge`, `updateExitNodeRow`
- `internal/ui/selfpage.ui`: the page template
- `internal/ui/peerpage.go`: `PeerPage`, `peerIPNCache`, `peerEngineCache`, `NewPeerPage`, `init`, `Bind`, `updateIcon`, `Update`, `updateIPN`, `updateEngine`, `peerName`, `peerIsExitNodeOption`, `peerIsOnline`, `peerIconNames`
- `internal/ui/peerpage.ui`: the page template
