---
name: verify-tray
description: Model-check Trayscale's system tray machine — Tray.Start and Close under the tray-icon setting including D-Bus Start failures, the dirty-cache behind the icon and menu items, SetSwitching replay and disabling, and the Switch account submenu managed by syncAccounts, rebuildAccountMenu, clearAccountMenu, and SetActiveProfile — using a TLA+ model whose guard constants are read from the code. Use when a change touches internal/tray/tray.go, initTray, startTray, Quit, or the tray-icon setting handler in internal/ui/app.go, or when running /verify-tray.
---

# Verify tray

The model in `model/Tray.tla` checks `internal/tray.Tray`: starting and closing the StatusNotifierItem under the `tray-icon` setting (including D-Bus `Start()` failures), updating the tray icon and menu items through the `dirty` cache, disabling and replaying state across `SetSwitching`, and synchronizing, renaming, rebuilding, placing, and checking items in the `Switch account` submenu.

## Run it

From the repo root:

```bash
.agents/skills/verify-tray/scripts/check-tray
```

It needs Java 11 or newer, `perl`, and `curl`. The first run downloads `tla2tools.jar` 1.7.4 to `~/.cache/trayscale/` and checks its sha256. Set `TLA2TOOLS_JAR` to use another copy. A run takes about 2 seconds. Use `--only <property>` to check one property alone.

Output and counterexamples go to `.agents/skills/verify-tray/out/`.

## What it checks

| Property | Plain meaning | Harm when broken |
|---|---|---|
| `OneItemWhileOn` | Starting when already running is a no-op, and closing removes the item so at most one tray item exists. | Duplicate tray icons appear, or toggling the setting off leaves a zombie icon. |
| `IconMatchesStatus` | The displayed icon matches the latest IPN status (offline, online, or active exit node). | The tray shows the wrong connection or exit-node state. |
| `ItemsMatchStatus` | Connect/Disconnect label and sensitivity, Exit Node enablement, and Self IP visibility match the latest status and `switching` hold. | Menu items stay greyed out after a switch finishes, or allow clicks while switching. |
| `AccountMenuMatchesProfiles` | The `Switch account` submenu exists iff at least 2 profiles are present, with the exact order and display labels of the profiles. | The account submenu shows stale names, wrong order, or appears with only one profile. |
| `AccountMenuPlaced` | Whenever the `Switch account` submenu is built, it is positioned immediately before the Quit separator. | The submenu appears below Quit at the bottom of the tray menu. |
| `AccountMenuDisabledWhileHeld` | The `Switch account` submenu is disabled while `SetSwitching(true)` is active and re-enabled when released. | Users can trigger overlapping profile switches from the tray during a hold. |
| `CurrentProfileChecked` | Exactly the active profile's radio item is checked in the `Switch account` submenu. | Two accounts appear checked at once, or the wrong account appears active. |

## Read the result

- `PASS` lists every property that held in every reachable state.
- `FAIL <property>` means a break; open the named `.out` file for the shortest counterexample trace.
- `TOOL ERROR` means TLC did not finish; read the `.out` file.

Read every result with the `/statechart` skill to turn a violation into its shortest path in plain words or inspect the reachable state graph.

## Real bug or modeling error

The script prints `code facts` first, extracted by regexes in `scripts/check-tray`:

| Constant | TRUE when the code has | Property that fails without it |
|---|---|---|
| `StartChecksExisting` | `Start` returns early when `t.item != nil` | `OneItemWhileOn` |
| `CloseResetsSwitching` | `Close` resets `t.switching = false` (currently `FALSE` on `master`, safe because `App` tracks hold state and `Start` re-applies `SetSwitching` via `initTray`) | (documented note) |
| `StatusIconChecksExit` | `statusIcon` returns `&statusIconExitNode` when `status.ExitNodeActive()` | `IconMatchesStatus` |
| `ConnKeyIncludesSwitching` | `dirty(connToggleHandle, connToggleLabel, t.switching)` includes `t.switching` | `ItemsMatchStatus` |
| `SwitchingReplaysLast` | `SetSwitching` replays `t.update(t.last)` when `t.last != nil` | `ItemsMatchStatus` |
| `SwitchingUpdatesAccount` | `SetSwitching` calls `t.accountItem.SetProps(tray.MenuItemEnabled(!switching))` | `AccountMenuDisabledWhileHeld` |
| `SyncRebuildsOnOrder` | `syncAccounts` calls `rebuildAccountMenu` when order/IDs change or `accountItem == nil` | `AccountMenuMatchesProfiles` |
| `SyncRenamesInPlace` | `syncAccounts` updates changed profile labels in place and updates `t.profileNames` | `AccountMenuMatchesProfiles` |
| `ClearRemovesSubmenu` | `clearAccountMenu` calls `t.accountItem.Remove()` and sets `t.accountItem = nil` | `AccountMenuMatchesProfiles` |
| `RebuildMovesBeforeQuit` | `rebuildAccountMenu` calls `t.accountItem.MoveBefore(t.quitSep)` | `AccountMenuPlaced` |
| `ActiveUnchecksOld` | `SetActiveProfile` sets `tray.Off` on the previously active profile item | `CurrentProfileChecked` |

## Where the model comes from

| Model action | Code |
|---|---|
| `ToggleTrayIcon` | `tray-icon` GSettings handler calling `startTray` / `tray.Close` (`internal/ui/app.go`, `internal/tray/tray.go:Start`, `Close`) |
| `UpdateIPN` | `Tray.Update` (`internal/tray/tray.go`) updating icon and menu items via `t.dirty` |
| `ToggleSwitching` | `App.setSwitching` calling `Tray.SetSwitching` (`internal/tray/tray.go`) while online |
| `UpdateProfiles` | `Tray.SetProfiles` -> `syncAccounts`, `rebuildAccountMenu`, `clearAccountMenu` (`internal/tray/tray.go`) |
| `SetActive` | `Tray.SetActiveProfile` (`internal/tray/tray.go`) |

## Bounds and assumptions

- Up to 5 operations (`MaxOps = 5`) and 1 D-Bus `Start()` failure (`MaxStartFails = 1`).
- 4 abstract IPN states (`"offline"`, `"online"`, `"exit"`, `"no_addr"`) and 4 profile configurations (1 profile, 2 profiles, renamed 2 profiles, reordered 2 profiles).
- `ToggleSwitching` only starts a hold when `appIPN` is online, matching `switchHold.offer(a.online, s)` in `internal/ui/switchhold.go`.

## Findings

None on current `master`; all 7 properties pass. (Note that `Tray.Close` does not reset `t.switching`, which stays benign only because `App` drives `SetSwitching` consistently across `Close`/`Start`.)

## Coverage

Sync commit: `9519976`

- `internal/tray/tray.go`: `Start`, `Close`, `Update`, `update`, `dirty`, `statusIcon`, `SetSwitching`, `SetProfiles`, `SetActiveProfile`, `syncAccounts`, `rebuildAccountMenu`, `clearAccountMenu`
- `internal/ui/app.go`: `initTray`, `startTray`, `setSwitching`, `tray-icon` setting handler
