---
name: verify-connection
description: Check Trayscale's App lifecycle machine, its connection, login, offline, operator check, and work spinner state, with the shared TLA+ connection model and a Go harness that runs the real App.update, showIPN, spin, stopSpin, and onAppActivate. Use when a change touches showIPN, the IPNStatus, EngineStatus, or FileStatus cases of App.update, setRunning, toggleConn, login, spin, stopSpin, operatorCheck, onAppActivate, the window's close-request handler, MainWindow.setStatus or Update, OfflinePage.Update, or the tray's OnConnToggle, or when running /verify-connection.
---

# Verify connection

The App keeps `a.online`, the status switch, the offline page, and the tray in step with what tailscaled reports. Going offline clears the engine status and waiting files. The first online status checks that the user is Tailscale's operator. Connecting a node that needs a login offers one instead of calling `SetRunning(true)`. `spin` and `stopSpin` count saves and sends in flight for the window's work spinner. Two tools check it:

- The TLA+ model in `.agents/fv/connection/` checks connecting, disconnecting, and logging in against the Bus, a dropped tailscaled, and the main thread. `MODEL.md` there describes it. This skill owns its App properties.
- The Go harness in `harness/fv_lifecycle_test.go` runs the real App: `update` for each status, engine update, and file list, `spin` and `stopSpin` around each piece of work as `saveFile` and `pushFile` do, `onAppActivate` to open the window, and the window's own close request to close it. It tries every sequence of these up to the bound and runs the main loop until it is idle after each step. The model leaves out the operator check and the spinner, so the harness covers them.

## Run it

From the repo root:

```bash
.agents/skills/verify-connection/scripts/check-connection
```

It needs Go and GTK 4 with libadwaita, and for the model Java 11 or newer, `perl`, and `curl` (see `MODEL.md`). Without a display it runs the harness under `xvfb-run`. The model takes about 20 seconds and the harness about a minute. `--only PROPERTY` checks one property. `MAX_DEPTH` sets the harness bound (default 6). Output goes to `out/`.

## What it checks

From the model:

| Property | Plain meaning | Harm when broken |
|---|---|---|
| `OfflineIdleAndCleared` | When the UI is offline and the main thread has caught up, engine and waiting state are cleared, stale engine updates that arrived while offline were ignored, and the offline page's login group is shown only in `NeedsLogin`. | Reconnecting shows leftover peer stats or a waiting-file list from the previous session, or hides the Sign in control. |
| `NeedsAuthPromptsLogin` | Toggling connect when `Latest` is `NeedsLogin` asks for auth rather than calling `SetRunning(true)`. | The switch pretends to connect, then nothing happens, or `tailscale up` runs with no way to log in. |
| `LoginSeesBrowseURL` | Starting `App.login` reliably observes the `BrowseToURL` that tailscaled published for that attempt. | The login URL is sitting on the bus, the 10s wait times out, and the user sees "Failed to start login" instead of a browser. |

From the harness:

| Property | Plain meaning | Harm when broken |
|---|---|---|
| `OnlineMatchesStatus` | `a.online` is true exactly when the last status is `Running`. | Actions, pages, and notifications follow a state tailscaled left. |
| `OfflineClearsEngine` | While offline, there is no engine status. | The window shows peers' traffic from before the disconnect. |
| `OfflineClearsWaiting` | While offline, there is no waiting-files list. | See Findings. |
| `OperatorCheckedOnce` | The operator check runs on the first online status and never again. | The operator dialog never shows, or shows on every reconnect. |
| `SpinCountsWork` | `spinnum` equals the saves and sends in flight. | The spinner spins forever or stops while work runs. |
| `SpinnerShowsWork` | While the window is open, the work spinner is visible exactly when work is in flight. | The window hides a save in progress, or shows one that finished. |
| `SpinnerShownOnOpen` | A window opened while work is in flight shows the spinner before the next `spin` or `stopSpin`. | See Findings. |
| `WindowFollowsStatus` | An open window shows the last status tailscaled reported. | The window shows a stale connection state. |

## Read the result

- `PASS` lists the properties that held. For the model, in every reachable state of that run. For the harness, after every sequence of steps up to the bound.
- `FAIL <property>` is a new break. For the model, open the `.out` file it names and read it with `/statechart`. For the harness, the lines under it are the shortest sequence of steps that breaks it.
- `KNOWN FINDING still present` is expected for the findings below. The check exits 0 when only those fail.
- `FIXED? <property> now passes` means a known finding is gone. Confirm the fix with a test, then remove the finding here and from the known list. The check exits 1 until you do.
- `TOOL ERROR` means a tool did not finish: TLC, or a harness that skipped or did not build. Read the file it names.
- `covered code changed since sync commit` lists the files below that changed. Recheck the model and harness against them, then move the sync commit.

## Bounds

The harness explores up to `MAX_DEPTH` steps (default 6) from eleven operations: five statuses (`Running` as the operator and as another user, `Stopped`, `NeedsLogin`, and `NoState` without `WantRunning` as after a drop), an engine update, a file list, work starting and finishing, and the window opening and closing. The application is not registered, so `notify` returns early and the notifications on an online change are not checked. The model's bounds are in `MODEL.md`.

Not covered by either tool: `App.Run`'s startup (`hideWindow`, `Hold`, and the remote instance path, which `startup_test.go` covers) and `showChangeControlServer`.

## Break tests

```bash
.agents/fv/run-breaks verify-connection
```

Each line of `breaks.tsv` changes the real code in a scratch worktree and must make its property fail:

| Break test | Mutation | Must fail |
|---|---|---|
| `double-spin` | `spin` adds 2 | `SpinCountsWork` |
| `stop-spin-shows` | `stopSpin` always shows the spinner | `SpinnerShowsWork` |
| `no-operator-latch` | `showIPN` never sets `operatorCheck` | `OperatorCheckedOnce` |
| `online-stale` | `showIPN` never updates `a.online` | `OnlineMatchesStatus` |
| `offline-keeps-engine` | `showIPN` keeps `a.engine` when offline | `OfflineClearsEngine` |
| `window-misses-status` | `showIPN` doesn't update the open window | `WindowFollowsStatus` |
| `model-offline-keeps-engine` | as `offline-keeps-engine`, in the model | `OfflineIdleAndCleared` |
| `model-no-auth-prompt` | `setRunning` never offers a login for `NeedsLogin` | `NeedsAuthPromptsLogin` |

## Findings

**A files list pushed just after going offline stays shown** (`OfflineClearsWaiting` in the harness, `OfflineIdleAndCleared` in the model). `showIPN` clears `a.waiting` when a status goes offline, but the `FileStatus` case of `App.update` has no online check. `Files.run` reads `Bus.latest` before its check, then `drain` and `push` run without a lock against `Bus.Run`. If the bus fires `changeState` and publishes `Stopped` after `drain` returns and before `push` calls `New`, the main loop gets the offline status first and the files list second. `Files` then resets without pushing an empty list, so `a.waiting` and the self page keep that list while offline, and `maybeAutoSaveFiles` can try to save from it. The harness found it as tailscaled reporting `Stopped` and then a list arriving. The model finds it as `FilesDrains`, an offline `BusPublishes`, then `FileArrives`, and its control, `MaxFiles = 0`, checks the rest of `OfflineIdleAndCleared` without lists. Reading `Bus.Run` (signals fire before `publish`), `filesRun.run`, `drain`, and `push` confirms the window; it is narrow and has not been seen on a desktop.

**A window opened during a save or send hides the work spinner** (`SpinnerShownOnOpen`). Start an auto-save or a send with the window closed, then open the window: `spin` ran before the window existed, `NewMainWindow` builds the spinner hidden from `mainwindow.ui`, and nothing sets it from `a.spinnum` until the next `spin` or `stopSpin`. The shortest path is a save starting and then the window opening. The harness found it, and reading `spin`, `stopSpin`, `onAppActivate`, and `mainwindow.ui` confirms that only `spin` and `stopSpin` set the spinner's visibility.

## Keep it in step

Sync commit: `9519976`

Move the sync commit only after you confirm, at the new commit, that the model's App actions, the code facts, and the harness still describe the code below. The script lists covered files changed since the sync commit. The repo squash merges, so after a PR that moved the sync commit merges, set it to the merge commit on `master`.

- `internal/ui/app.go`: `App.update`, `showIPN`, `spin`, `stopSpin`, `setRunning`, `toggleConn`, `login`, `onAppActivate`, `App.Run` (`New` and `NewEngine` via `IdleAdd`)
- `internal/ui/mainwindow.go`: `setStatus`, `MainWindow.Update`, `updateStatusSwitch`
- `internal/ui/mainwindow.ui`: `WorkSpinner`
- `internal/ui/offlinepage.go`: `OfflinePage.Update`, `NeedsAuthGroup`
- `internal/tsutil/poller.go`: `IPNStatus.Online`, `IPNStatus.NeedsAuth`, `IPNStatus.OperatorIsCurrent`
- `internal/tsutil/client.go`: `StartLogin`
- `internal/tsutil/bus.go`: `WaitBrowseURL`, `Next`
- `internal/tsutil/files.go`: `filesRun` (`run`, `drain`, `online`, `push`)
- `internal/tray/tray.go`: `OnConnToggle`
- `go.mod`: the `tailscale.com` version
