---
name: verify-page-caches
description: Model-check the incremental update caches in SelfPage and PeerPage — selfIPNCache, peerIPNCache, peerEngineCache, updateExitNodeRow, Bind replaying cached title/icon/attention/badge onto a new AdwViewStackPage after restack, and IconTheme::changed refreshing peer icons — by proving the long-lived cached pages stay identical to freshly built pages across every sequence of status, file, traffic, theme, and restack updates. Use when a change touches internal/ui/selfpage.go, internal/ui/peerpage.go, or the IconTheme::changed handler in internal/ui/app.go, or when running /verify-page-caches.
---

# Verify page caches

The model in `model/PageCaches.tla` checks that the incremental change caches in `SelfPage` (`selfIPNCache`) and `PeerPage` (`peerIPNCache`, `peerEngineCache`) never cause a long-lived page or its rebound `AdwViewStackPage` to drift from a freshly constructed page given the same inputs.

- `self`: `SelfPage.UpdateIPN`, `SelfPage.UpdateFiles`, `updateExitNodeRow`, and `SelfPage.Bind` across self-node changes, exit-node changes (including peer-name edits and Mullvad vs regular exit nodes), incoming file count changes, and stack page rebinds.
- `peer`: `PeerPage.updateIPN` (including its early-return fast path), `PeerPage.updateEngine`, `PeerPage.Bind`, and `IconTheme::changed` across peer edits, exit-node changes, file-target availability, switch sync state, traffic counters, icon theme changes, and stack page rebinds.

## Run it

From the repo root:

```bash
.agents/skills/verify-page-caches/scripts/check-page-caches
```

It needs Java 11 or newer, `perl`, and `curl`. The first run downloads `tla2tools.jar` 1.7.4 to `~/.cache/trayscale/` and checks its sha256. Set `TLA2TOOLS_JAR` to use another copy. A full run takes about 5 seconds. Use `--only <property>` to check one property alone.

Output and counterexamples go to `.agents/skills/verify-page-caches/out/`.

## What it checks

| Part | Property | Plain meaning | Harm when broken |
|---|---|---|---|
| `self` | `SelfPageMatchesFresh` | `SelfPage`'s title, exit-node row subtitle and activatability, and preferences match a fresh page for the current status. | The self page shows a stale exit-node label, non-clickable row, or old name/prefs after an update. |
| `self` | `SelfStackMatchesFresh` | After any update or `Bind` to a new `AdwViewStackPage`, the sidebar title and incoming-file badge match the current status and waiting file count. | Restacking the sidebar drops the self page's title or incoming-file badge. |
| `peer` | `PeerPageMatchesFresh` | `PeerPage`'s title, `sendFile` action sensitivity, exit-node state, and Rx/Tx traffic counters match a fresh page for the current IPN + Engine status. | A peer page skips updating `sendFile`, exit-node state, or traffic bytes after an early return. |
| `peer` | `PeerStackMatchesFresh` | After any update, icon-theme change, or `Bind` to a new `AdwViewStackPage`, the sidebar title, needs-attention dot, and icon name match fresh state. | Restacking or switching icon theme leaves a peer with a blank/wrong icon or missing attention dot. |

## Read the result

- `PASS` lists every property that held in every reachable state.
- `FAIL <property>` means a break; open the named `.out` file to inspect the shortest counterexample trace.
- `TOOL ERROR` means TLC did not finish; read the `.out` file.

Read every result with the `/statechart` skill to turn a violation into its shortest path in plain words or inspect the reachable state graph.

## Real bug or modeling error

The script prints `code facts` first, extracted by regexes in `scripts/check-page-caches`:

| Constant | TRUE when the code has | Property that fails without it |
|---|---|---|
| `SelfBindReplaysTitle` | `SelfPage.Bind` replays `page.ipn.stackTitle` when `page.ipn.init` | `SelfStackMatchesFresh` |
| `SelfBindReplaysBadge` | `SelfPage.Bind` calls `page.applyIncomingBadge()` | `SelfStackMatchesFresh` |
| `SelfExitSubtitleChecked` | `updateExitNodeRow` updates `ExitNodeRow.SetSubtitle` when `!c.exitNodeRowInit \|\| c.exitNodeSubtitle != subtitle` | `SelfPageMatchesFresh` |
| `SelfExitActiveChecked` | `updateExitNodeRow` updates `ExitNodeRow.SetActivatable` when `!c.exitNodeRowInit \|\| c.exitNodeActive != activatable` | `SelfPageMatchesFresh` |
| `SelfSameSelfChecksInit` | `SelfPage.UpdateIPN` sets `sameSelf := c.init && self == page.peer` | `SelfPageMatchesFresh` |
| `SelfSamePrefsChecksInit` | `SelfPage.UpdateIPN` sets `samePrefs := c.init && status.Prefs == c.prefs` | `SelfPageMatchesFresh` |
| `PeerSkipChecksAll` | `PeerPage.updateIPN`'s early return checks `samePeer && c.sendFile == sendFile && c.exitNode == exitNode && page.exitSwitch.synced` | `PeerPageMatchesFresh`, `PeerStackMatchesFresh` |
| `PeerBindReplaysTitle` | `PeerPage.Bind` replays `stackTitle` and `SetNeedsAttention(page.ipn.exitNode)` when `page.ipn.init` | `PeerStackMatchesFresh` |
| `PeerBindReplaysIcon` | `PeerPage.Bind` replays `page.iconName` or calls `page.updateIcon()` | `PeerStackMatchesFresh` |
| `PeerThemeUpdatesIcon` | `app.go`'s `IconTheme::changed` handler calls `page.updateIcon()` on every `*PeerPage` | `PeerStackMatchesFresh` |
| `PeerEngineChecksInit` | `PeerPage.updateEngine` checks `!c.init \|\| c.rxBytes != peer.RxBytes` (handling initial 0-byte traffic) | `PeerPageMatchesFresh` |

## Where the model comes from

| Part / Actions | Code |
|---|---|
| `self`: `SelfUpdateIPN`, `SelfUpdateFiles`, `SelfRebind` | `SelfPage.UpdateIPN`, `updateExitNodeRow`, `UpdateFiles`, `applyIncomingBadge`, `Bind` (`internal/ui/selfpage.go`) |
| `peer`: `PeerUpdateIPN`, `PeerUpdateEngine`, `PeerUserTogglesSwitch`, `PeerThemeChanged`, `PeerRebind` | `PeerPage.updateIPN`, `updateEngine`, `updateIcon`, `Bind` (`internal/ui/peerpage.go`), `IconTheme::changed` (`internal/ui/app.go:314-323`) |

## Bounds and assumptions

- `self`: up to 4 operations (`MaxOps = 4`) across 2 self names, 3 exit-node states (none, peer, Mullvad), 2 prefs versions, and 0..2 incoming files.
- `peer`: up to 3 operations (`MaxOps = 3`) across 2 peer versions, exit-node on/off, `sendFile` on/off, 2 icon themes, and 0/100 traffic counters.
- `cachedSwitch`'s own GTK `state-set` / animation behavior is verified in `/verify-switch-sync`.

## Findings

None on current `master`; all 4 properties pass across `self` and `peer`.

## Coverage

Sync commit: `5f34a54`

- `internal/ui/selfpage.go`: `selfIPNCache`, `UpdateIPN`, `updateExitNodeRow`, `UpdateFiles`, `applyIncomingBadge`, `Bind`
- `internal/ui/peerpage.go`: `peerIPNCache`, `peerEngineCache`, `updateIPN`, `updateEngine`, `updateIcon`, `Bind`
- `internal/ui/app.go`: `IconTheme::changed` handler
