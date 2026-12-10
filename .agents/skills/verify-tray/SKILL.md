---
name: verify-tray
description: Check Trayscale's system tray machine, Tray with its Start and Close lifecycle under the tray-icon setting, the dirty cache behind its icon and menu items, the SetSwitching hold, and the Switch account submenu from syncAccounts, rebuildAccountMenu, clearAccountMenu, and SetActiveProfile, with a Go harness that runs every sequence of the calls App makes against the real Tray and deedles.dev/tray on a private D-Bus bus and reads the icon and menu as a tray host does. Use when a change touches internal/tray/tray.go or profile.go, initTray, startTray, Quit, the tray-icon case of App.Run's settings handler, the tray calls in App.update or setSwitching in internal/ui/app.go, or the deedles.dev/tray version, or when running /verify-tray.
---

# Verify the system tray

`Tray` owns the tray icon and its menu. App starts it when the `tray-icon` setting turns on and closes and drops it when the setting turns off. Each `IPNStatus` goes to `Update`, which picks the icon and the labels and sensitivity of Connect, the exit node toggle, and This machine, and sends only what changed since the last call through the `dirty` cache. `SetSwitching` disables those items and the Switch account submenu while a profile switch is held, then replays the last status. Each `ProfileStatus` goes to `SetProfiles` and then `SetActiveProfile`: with more than one profile, `syncAccounts` rebuilds the submenu when the IDs or their order change, renames items in place otherwise, and `SetActiveProfile` moves the radio check.

The harness in `harness/fv_tray_test.go` starts a private `dbus-daemon` with a fake `org.kde.StatusNotifierWatcher`, and makes the same calls in the same order as App: `initTray` and `startTray` for the setting turning on, `Close` and a nil tray for it turning off, `Update` for a status, `SetProfiles` then `SetActiveProfile` for a profile list, and `SetSwitching` for a hold. After each step it reads the item's `IconPixmap` property and the menu's `GetLayout` over D-Bus, as a host does, and compares them with what App's latest status, profile list, and hold call for. `harness/pkg/internal/tsutil/fv_tray_status.go` builds statuses with a self node, which `tsutil` doesn't export. TLA+ isn't needed: every call runs on the GTK main thread, and the menu's own concurrency is checked in `deedles.dev/tray`.

## Run it

From the repo root:

```bash
.agents/skills/verify-tray/scripts/check-tray
```

It needs Go and `dbus-daemon`, and no display. It takes about 4 minutes. `--only PROPERTY` checks one property and stops at its first failure. `MAX_DEPTH` sets the bound (default 4). Output goes to `out/`.

## What it checks

| Property | Plain meaning | Harm when broken |
|---|---|---|
| `OneItemWhileOn` | One tray item is on the bus while the setting is on, and none while it's off. | Two Trayscale icons in the tray, or one that stays after the setting is turned off. |
| `IconMatchesStatus` | The icon is the one for the latest status: inactive when not Running, exit node when one is set, active otherwise. | The tray shows connected while offline, or hides that traffic goes through an exit node. |
| `ItemsMatchStatus` | Show, Connect or Disconnect, the exit node toggle, This machine, and Quit have the labels and sensitivity the latest status and hold call for, in order. | The menu offers Connect while connected, or lets you toggle the exit node during a switch. |
| `AccountMenuMatchesProfiles` | Switch account appears only with more than one profile, and lists them in order under their names, with `_` escaped, as radio items. | The submenu lists a removed account, misses a new one, or shows an old name. |
| `AccountMenuPlaced` | Switch account sits just above the separator before Quit. | Switch account ends up under Quit. |
| `AccountMenuDisabledWhileHeld` | Switch account is disabled exactly while a switch is held. | You can start a second switch during the first, or can't switch after one. |
| `CurrentProfileChecked` | Exactly the current profile's item is checked. | The tray marks the wrong account as current, or two. |

## Read the result

- `PASS` lists the properties that held after every sequence of steps up to the bound.
- `FAIL <property>` is a new break. The lines under it are the shortest sequence of steps that breaks it, in App's terms.
- `TOOL ERROR` means the harness skipped, so `dbus-daemon` is missing, or did not build. Read `out/harness/run.out`.
- `covered code changed since sync commit` lists the files below that changed. Recheck the harness against them, then move the sync commit.

## Bounds

Up to `MAX_DEPTH` steps (default 4) after the app starts with the setting on, from 13 operations: the setting turning on and off, four statuses (Stopped, Running, Running with an exit node, Running with a self node but no address), five profile lists (A and B with either current, B renamed with an underscore, B and A reordered, A alone), and a hold starting and ending. A hold only starts once there is a status, as `switchHold` starts from one. Clicks on the menu are not covered: their handlers only queue work on the main thread, which `/verify-connection`, `/verify-exit-node-selection`, and `/verify-profiles` check. Quit closes the tray and ends the app, so `Close` followed by `Start` on the same `Tray` doesn't happen and isn't explored; that is also why `Close` leaving `switching` set is harmless. `Start` reads `t.item` before it locks `t.m`, but `Start` and `Close` only run on the main thread, from `startTray`, `Quit`, and the settings handler, so nothing races with that read.

## Break tests

```bash
.agents/fv/run-breaks verify-tray
```

Each line of `breaks.tsv` changes the real code in a scratch worktree and must make its property fail:

| Break test | Mutation | Must fail |
|---|---|---|
| `start-twice` | `Start` doesn't return early when the item exists | `OneItemWhileOn` |
| `no-exit-icon` | `statusIcon` never picks the exit node icon | `IconMatchesStatus` |
| `conn-key-ignores-switching` | Connect's `dirty` key leaves out `switching` | `ItemsMatchStatus` |
| `switching-no-replay` | `SetSwitching` doesn't replay the last status | `ItemsMatchStatus` |
| `rebuild-on-length-only` | `syncAccounts` rebuilds only when the number of profiles changes | `AccountMenuMatchesProfiles` |
| `labels-not-updated` | `syncAccounts` doesn't rename items in place | `AccountMenuMatchesProfiles` |
| `clear-keeps-submenu` | `clearAccountMenu` doesn't remove the submenu | `AccountMenuMatchesProfiles` |
| `no-move-before-quit` | `rebuildAccountMenu` doesn't move the submenu above Quit | `AccountMenuPlaced` |
| `account-ignores-hold` | `SetSwitching` doesn't touch the submenu | `AccountMenuDisabledWhileHeld` |
| `old-radio-kept` | `SetActiveProfile` doesn't uncheck the old item | `CurrentProfileChecked` |

## Findings

None. Every property holds up to the bound.

## Keep it in step

Sync commit: `7e09b54`

Move the sync commit only after you confirm, at the new commit, that the harness still describes the code below. The script lists covered files changed since the sync commit. The repo squash merges, so after a PR that moved the sync commit merges, set it to the merge commit on `master`.

- `internal/tray/tray.go`: `Tray`, `Start`, `Close`, `Update`, `dirty`, `SetSwitching`, `update`, `updateStatusIcon`, `statusIcon`, `selfTitle`, `connToggleText`, `exitToggleText`, `SetProfiles`, `syncAccounts`, `clearAccountMenu`, `rebuildAccountMenu`, `SetActiveProfile`
- `internal/tray/profile.go`: `profileName`, `escapeMnemonics`
- `internal/ui/app.go`: `initTray`, `startTray`, `Quit`, the tray calls in the `ProfileStatus` case of `App.update`, `setSwitching`, `showIPN`'s `Update` call, the `tray-icon` case of `Run`'s settings handler
- `go.mod`: the `deedles.dev/tray` version
