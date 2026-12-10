---
name: verify-switch-hold
description: Check Trayscale's profile-switch hold, switchHold and the SetSwitching fan-out to the tray and the window, with the shared TLA+ model of profiles and files and a Go harness that runs the real switchHold. Use when a change touches internal/ui/switchhold.go, the IPNStatus case of App.update, switchTimeout, setSwitching, syncWindow, syncActions, onAppActivate's SetSwitching call, MainWindow.SetSwitching, or the tray's SetSwitching, or when running /verify-switch-hold.
---

# Verify the switch hold

While tailscaled switches profiles it reports `NoState` and then `Starting` before `Running`. `switchHold` holds those statuses back while online, so a switch doesn't look like a disconnect. A hold's start calls `setSwitching(true)`, which disables the tray's Tailscale items and the window, and arms a `switchTimeout` fallback that shows the latest held status if the switch stalls. A generation number keeps an old hold's timer from ending a newer hold. Two tools check it:

- The TLA+ model in `.agents/fv/profiles-and-files/` checks one hold against the bus, `Files`, the tray, and the window. `MODEL.md` there describes it. This skill owns its hold properties.
- The Go harness in `harness/fv_switchhold_test.go` runs the real `switchHold` the way `App.update` drives it: every status goes through `offer`, a start arms a timer that captures its generation, and a timer firing calls `expire` with it. It tries every sequence of statuses (online or not, five states, `WantRunning` or not) and timer firings up to the bound, so it covers holds that follow each other, which the model's one switch doesn't.

## Run it

From the repo root:

```bash
.agents/skills/verify-switch-hold/scripts/check-switch-hold
```

It needs Go and GTK 4 with libadwaita, since package `ui` loads them, and for the model Java 11 or newer, `perl`, and `curl` (see `MODEL.md`). Without a display it runs the harness under `xvfb-run`. The model's runs take about twelve minutes on 8 cores and are cached in `.agents/fv/profiles-and-files/out/cache/` for the other skills on the model. The harness takes about 30 seconds, most of it building. `--only PROPERTY` checks one property, `--run RUN` one model run. `MAX_DEPTH` sets the harness bound (default 6). Output goes to `out/`.

## What it checks

From the model:

| Property | Plain meaning | Harm when broken |
|---|---|---|
| `SwitchStaysConnected` | A profile switch that doesn't stall never shows Tailscale as offline, so it sends neither `Tailscale Status` notification. | Every switch flashes `Not Connected`, tears down the peer pages, and sends a disconnected and a connected notification. |
| `HoldEnds` | Once a switch has reached `Running`, or stalled and the 5-second fallback has fired, nothing is held, the tray and the window are enabled, and they show tailscaled's state. | The window stays greyed out, or keeps showing the old profile, after the switch is over. |
| `HeldStateDisabled` | While a switch is held, the tray's Tailscale items are disabled and an open window's content is insensitive. | You click a peer, a file, or the status switch of the profile you just left. |
| `NoStaleFilesShown` | When the window is enabled and the self page shows a list taken from a profile, that profile is the one currently logged in. | After a switch you still see the old account's files, and saving or deleting one can hit the new account. |
| `NoStaleFilesAfterHold` | Once a switch has reached `Running`, or stalled and the 5-second fallback has fired, and the bus has been applied, an enabled self page does not still show the previous profile's files. | The hold ends, the window is usable, and the old account's files stay on the page until the next file list arrives. |
| `NoStaleRowsWithoutList` | Once a switch has settled and the window is enabled, a self page that shows a previous profile's files has a list behind it: with no list in `a.waiting`, the page doesn't keep old rows. | The hold ends with no new list, and the old account's files stay on the page. |

From the harness:

| Property | Plain meaning | Harm when broken |
|---|---|---|
| `HoldOnlySwitching` | `offer` holds a status exactly when the shown status is online and the new one is `NoState` or `Starting` with `WantRunning`. | A real disconnect or logout is hidden, or a switch flashes offline. |
| `StartOncePerHold` | `offer` reports a start only for the first held status of a hold. | Each held status arms another fallback timer and calls `setSwitching(true)` again. |
| `ActiveMatchesHold` | `active` is true exactly while a hold is in progress. | The window stays disabled after a switch, or files are updated during one. |
| `StaleTimerIgnored` | A timer armed by a hold that has ended does nothing, even while a newer hold is active. | An old timer ends a newer hold early and shows `Starting` as offline. |
| `ExpireShowsLatest` | A hold's own timer returns the latest held status and ends the hold. | The fallback shows an older status than tailscaled's latest one. |

## Read the result

- `PASS` lists the properties that held. For the model, in every reachable state of that run. For the harness, after every sequence of steps up to the bound.
- `FAIL <property>` is a new break. For the model, open the `.out` file it names and read it with `/statechart`. For the harness, the lines under it are the shortest sequence of steps that breaks it.
- `KNOWN FINDING still present` is expected for the findings below. The check exits 0 when only those fail.
- `FIXED? <property> now passes` means a known finding is gone. Confirm the fix with a test, then remove the finding here and from the known list. The check exits 1 until you do.
- `TOOL ERROR` means a tool did not finish: TLC, or a harness that skipped or did not build. Read the file it names.
- `covered code changed since sync commit` lists the files below that changed. Recheck the model and harness against them, then move the sync commit.

## Bounds

The harness explores up to `MAX_DEPTH` steps (default 6) from 23 operations: 20 statuses and up to three timers firing. At most three timers are armed per sequence. The model's bounds, one switch and so one hold, are in `MODEL.md`.

## Break tests

```bash
.agents/fv/run-breaks verify-switch-hold
```

Each line of `breaks.tsv` changes the real code in a scratch worktree and must make its property fail:

| Break test | Mutation | Must fail |
|---|---|---|
| `stale-timer-ends-hold` | `expire` drops its generation check | `StaleTimerIgnored` |
| `start-every-offer` | `offer` reports a start for every held status | `StartOncePerHold` |
| `hold-without-want-running` | `switching` ignores `WantRunning` | `HoldOnlySwitching` |
| `expire-keeps-hold` | `expire` returns the held status without clearing it | `ActiveMatchesHold` |
| `expire-returns-nil` | `expire` clears the hold and returns nil | `ExpireShowsLatest` |
| `never-hold` | `App.update` offers every status as if offline | `SwitchStaysConnected` |
| `hold-never-reenables` | `App.update` doesn't call `setSwitching(false)` when a hold ends on a new status | `HoldEnds` |
| `actions-ignore-hold` | `syncActions` enables actions whenever online, even during a hold | `HeldStateDisabled` |
| `model-sync-skips-empty` | `syncWindow` doesn't clear the self page's files when `a.waiting` is nil | `NoStaleRowsWithoutList` |
| `model-rows-drop-profile` | `UpdateFiles` doesn't set `fileProf` from the list | `NoStaleFilesShown` |
| `model-init-drops-profile` | `SelfPage.init` doesn't set `fileProf` from `a.waiting` | `NoStaleFilesAfterHold` |

## Findings

Known findings in the model, described with their paths in `MODEL.md`:

- `NoStaleFilesShown` and `NoStaleFilesAfterHold` in `switches`, `autosave`, and `returns`: the self page can show the previous profile's files after a switch, until `Files`' next list. Saving or deleting one of them fails its profile check.

The harness properties hold.

## Keep it in step

Sync commit: `458b970`

Move the sync commit only after you confirm, at the new commit, that the model's hold actions, the code facts, and the harness still describe the code below. The script lists covered files changed since the sync commit. The repo squash merges, so after a PR that moved the sync commit merges, set it to the merge commit on `master`.

- `internal/ui/switchhold.go`: `switchHold` (`offer`, `active`, `expire`), `switching`
- `internal/ui/app.go`: the `IPNStatus` case of `App.update`, `switchTimeout`, `showIPN`, `setSwitching`, `syncWindow`, `syncActions`, `onAppActivate`
- `internal/ui/mainwindow.go`: `SetSwitching`, `holdSidebar`
- `internal/tray/tray.go`: `SetSwitching`, `update`
