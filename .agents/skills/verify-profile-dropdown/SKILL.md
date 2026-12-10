---
name: verify-profile-dropdown
description: Check the window's profile drop-down machine, MainWindow.updateProfiles with its updatingProfiles guard and the selected-item handler, with a Go harness that explores every sequence of profile lists and user picks against the real App and MainWindow, with profile switches going to a fake LocalAPI. Use when a change touches updateProfiles, updatingProfiles, activeProfileID, profileModel, profileSortModel, the ProfileDropDown selected-item handler, or newStringSorter in internal/ui/mainwindow.go, listmodels.UpdateStrings or Index, or the ProfileStatus case of App.update, or when running /verify-profile-dropdown.
---

# Verify the profile drop-down

The window's profile drop-down lists each profile's name, sorted, and selects the current one. `updateProfiles` sets `updatingProfiles` while it rewrites the list with `listmodels.UpdateStrings` and selects the current row, so the drop-down's `selected-item` handler ignores those changes. When the user picks a row, the handler finds the profile by name and, unless it is already current, switches to it on a goroutine. The Go harness in `harness/fv_dropdown_test.go` runs the real `App.update` with each `ProfileStatus`, as `Profiles.New` sends it, and sets the drop-down's selection as GTK does for a pick. A fake LocalAPI on a socket that `harness/pkg/internal/tsutil/fv_socket.go` points `tsutil` at records each switch. It tries every sequence of five profile lists and picks of three rows up to the bound. TLA+ isn't needed: everything here runs on the main thread, and the switch's effect on the list comes back as a later `ProfileStatus`, which the steps already cover. `/verify-profiles` checks that the list reaches the drop-down across switches.

## Run it

From the repo root:

```bash
.agents/skills/verify-profile-dropdown/scripts/check-profile-dropdown
```

It needs Go, GTK 4, libadwaita, and a display; without one it runs under `xvfb-run`. It takes about 30 seconds. `--only PROPERTY` checks one property. `MAX_DEPTH` sets the bound (default 4). Output goes to `out/`.

## What it checks

| Property | Plain meaning | Harm when broken |
|---|---|---|
| `ListNeverSwitches` | A profile list from tailscaled never sends a profile switch. | Refreshing the list switches the user to another account. |
| `EachProfileListed` | The drop-down has one row for each profile. | See Findings. |
| `PickSwitchesToRow` | Picking a row switches once to that row's profile, or not at all when it is current. | Picking an account does nothing, switches to another one, or switches twice. |
| `CurrentProfileSelected` | After a list, the drop-down selects the current profile's row. | The drop-down shows another account as current. |

## Read the result

- `PASS` lists the properties that held after every sequence of steps up to the bound.
- `FAIL <property>` is a new break. The lines under it are the shortest sequence of steps that breaks it.
- `KNOWN FINDING still present` is expected for the finding below, and only when the rows are that one row for A and A2 with A2 current. Any other `EachProfileListed` mismatch is `FAIL` and the check exits 1. The check exits 0 when only the known row fails.
- `FIXED? <property> now passes` means the finding is gone. Confirm the fix with a test, then remove it here and from `fvDropKnown`. The check exits 1 until you do.
- `TOOL ERROR` means the harness skipped, so GTK did not start, or did not build. Read `out/harness/run.out`.
- `covered code changed since sync commit` lists the files below that changed. Recheck the harness against them, then move the sync commit.

## Bounds

Up to `MAX_DEPTH` steps (default 4) from eight operations: lists of A and B with either current, C, B, and A in reverse order, A alone, and two profiles with the same name on different tailnets, and picks of rows 0 to 2. A pick of the selected row, or of a row past the end, is skipped, as GTK sends nothing for it. `PickSwitchesToRow` is not checked for a row two profiles share. The build's `metadata.Private` flag, which lists every profile as `profile@example.com` for screenshots, is off; with it on, `updateProfiles` looks up the current row by the real name, so nothing is selected.

## Break tests

```bash
.agents/fv/run-breaks verify-profile-dropdown
```

Each line of `breaks.tsv` changes the real code in a scratch worktree and must make its property fail:

| Break test | Mutation | Must fail |
|---|---|---|
| `switch-to-current` | a pick of the current profile still switches | `PickSwitchesToRow` |
| `no-update-guard` | the handler ignores `updatingProfiles` and switches to the current profile | `ListNeverSwitches` |
| `no-reselect` | `updateProfiles` doesn't select the current row | `CurrentProfileSelected` |
| `lookup-wrong-name` | the handler finds the first profile whose name differs from the row | `PickSwitchesToRow` |
| `extra-row` | `updateProfiles` also yields `zzz-extra@example.com`, a row no profile has | `EachProfileListed` |

## Findings

**Two profiles with the same name share one row** (`EachProfileListed`). The same login on two tailnets gives two profiles with the same `Name`. `updateProfiles` builds the rows from names with `listmodels.UpdateStrings`, which keeps one row per string, and the `selected-item` handler finds the profile by name with `slices.IndexFunc`, so it always picks the first. From the window you can't switch between the two; the tray's submenu uses IDs and can. The harness's path is a single list of A and A2 with A2 current, shown as one row. That is the only counterexample recorded as this finding. A row the profiles do not have, or any other mismatch, fails the check. The `TODO` above the lookup in `NewMainWindow` says the same.

## Keep it in step

Sync commit: `def02eb`

Move the sync commit only after you confirm, at the new commit, that the harness still describes the code below. The script lists covered files changed since the sync commit. The repo squash merges, so after a PR that moved the sync commit merges, set it to the merge commit on `master`.

- `internal/ui/mainwindow.go`: the `ProfileDropDown` `selected-item` handler in `NewMainWindow`, `updateProfiles`
- `internal/ui/ui.go`: `newStringSorter`
- `internal/listmodels/listmodels.go`: `UpdateStrings`, `Index`
- `internal/ui/app.go`: the `ProfileStatus` case of `App.update`
- `internal/tsutil/sources.go`: `Profiles.Switch`
