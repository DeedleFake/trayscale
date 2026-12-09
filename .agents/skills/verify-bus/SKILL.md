---
name: verify-bus
description: Check Trayscale's IPN bus machine, Bus with its watcher, publish and SetRunning hold gate, and signal chain, with the shared TLA+ connection model and a Go harness that runs the real Bus against a fake LocalAPI stream. Use when a change touches Bus.Run, watch, watchOnce, publish, SetRunning, run, fire, signals, busSignal, Latest, Online, Next, WaitBrowseURL, or watchState.apply in internal/tsutil/bus.go, or IPNStatus in poller.go, or when running /verify-bus.
---

# Verify the bus

`Bus` follows tailscaled's IPN bus. Its watcher folds each notify into the latest state and sends what changed to `Run`, which fires signals at once and publishes the new status through `New`. While `SetRunning` runs `tailscale up` or `down`, `Run` holds publishing but not signals or engine updates, then publishes what arrived. A failed `SetRunning` resends the latest status so the UI can undo its switch. When the connection drops, the watcher sends a `NoState` status with empty prefs and reconnects every 5 seconds. Two tools check it:

- The TLA+ model in `.agents/fv/connection/` checks the hold and reconnects against tailscaled and the App. `MODEL.md` there describes it. This skill owns its bus properties.
- The Go harness in `harness/fv_bus_test.go` runs the real `Bus.Run` against a fake LocalAPI on the test socket from `TestMain` that streams the notifies the harness picks. The `setRunning` test seam blocks until the harness picks a result. It tries every sequence of four states, engine updates, `SetRunning` starts, successes, and failures, and a dropped connection up to the bound, waiting after each step until `Run` and the watcher are both blocked.

## Run it

From the repo root:

```bash
.agents/skills/verify-bus/scripts/check-bus
```

It needs Go, and for the model Java 11 or newer, `perl`, and `curl` (see `MODEL.md`). The model takes about 20 seconds and the harness about 20. `--only PROPERTY` checks one property. `MAX_DEPTH` sets the harness bound (default 6). Output goes to `out/`.

## What it checks

From the model:

| Property | Plain meaning | Harm when broken |
|---|---|---|
| `SetRunningHoldReleases` | A `SetRunning` hold always releases, and after a failed call has settled the status switch matches the shown state. | The UI stays on a suppressed in-between status, or the switch stays flipped after a failed start or stop. |
| `DaemonReconnectResyncs` | When tailscaled drops and comes back, `Bus` reconnects and `App.online` converges to the daemon's real state. | The window keeps showing "connected" after tailscaled is gone, or stays offline after it is back. |
| `NoDeadlock` | A finished `SetRunning` call never leaves publishing held. | Status updates stop reaching the UI. |

From the harness:

| Property | Plain meaning | Harm when broken |
|---|---|---|
| `PublishesLatest` | Outside a hold, a new state reaches `New` once, becomes `latest`, and fires `changePublished`. | The UI misses a state, or `Next` and `WaitBrowseURL` never wake. |
| `SignalsNotHeld` | A state change fires `changeState` even during a hold. | `Files` and `Profiles` stop following tailscaled while a connect is in flight. |
| `HoldDefersPublish` | No status reaches `New` during a `SetRunning` hold. | The window flickers through `Starting` and the steps on the way. |
| `ReleasePublishesPending` | When a hold ends, the latest state that arrived during it is published, and nothing is published when nothing arrived. | The UI stays on the state before the connect. |
| `FailureResends` | A failed `SetRunning` with nothing pending passes the latest status to `New` again. | The status switch stays flipped after a failed connect. |
| `EngineNotHeld` | An engine update reaches `NewEngine` once, even during a hold. | Peer traffic stops updating during a connect. |
| `DropPublishesNoState` | When the connection drops, `latest` becomes a `NoState` status without `WantRunning`, published once. | The UI keeps showing a connected state while tailscaled is gone, or `switchHold` holds the drop as a switch. |

## Read the result

- `PASS` lists the properties that held. For the model, in every reachable state of that run. For the harness, after every sequence of steps up to the bound.
- `FAIL <property>` is a new break. For the model, open the `.out` file it names and read it with `/statechart`. For the harness, the lines under it are the shortest sequence of steps that breaks it.
- `KNOWN FINDING still present` is expected for the findings below. The check exits 0 when only those fail.
- `FIXED? <property> now passes` means a known finding is gone. Confirm the fix with a test, then remove the finding here and from the known list. The check exits 1 until you do.
- `TOOL ERROR` means a tool did not finish: TLC, or a harness that skipped or did not build. Read the file it names.
- `covered code changed since sync commit` lists the files below that changed. Recheck the model and harness against them, then move the sync commit.

## Bounds

The harness explores up to `MAX_DEPTH` steps (default 6) from nine operations. The reconnect after a drop waits 5 seconds, so the harness doesn't reconnect; the model's `DaemonReconnectResyncs` covers it. `watchState.apply`'s folding of prefs, peers, and identity is covered by `TestWatchStateApply`, and `Online` and `WaitBrowseURL` by `TestBusOnline` and `TestWaitBrowseURLSeesPublishDuringStart`. The model's bounds are in `MODEL.md`.

## Break tests

```bash
.agents/fv/run-breaks verify-bus
```

Each line of `breaks.tsv` changes the real code in a scratch worktree and must make its property fail:

| Break test | Mutation | Must fail |
|---|---|---|
| `publish-while-held` | `Run` publishes while `SetRunning` holds | `HoldDefersPublish` |
| `no-resend` | `SetRunning` never queues a resend after a failure | `FailureResends` |
| `hold-signals` | `Run` fires signals only while nothing holds | `SignalsNotHeld` |
| `hold-engine` | `Run` passes engine updates only while nothing holds | `EngineNotHeld` |
| `drop-silent` | `watch` sends no `NoState` when the connection drops | `DropPublishesNoState` |
| `publish-no-signal` | `publish` doesn't fire `changePublished` | `PublishesLatest` |
| `model-drop-silent` | as `drop-silent`, in the model | `DaemonReconnectResyncs` |
| `model-no-resend` | as `no-resend`, in the model | `SetRunningHoldReleases` |

## Findings

None.

## Keep it in step

Sync commit: `9519976`

Move the sync commit only after you confirm, at the new commit, that the model's bus actions, the code facts, and the harness still describe the code below. The script lists covered files changed since the sync commit. The repo squash merges, so after a PR that moved the sync commit merges, set it to the merge commit on `master`.

- `internal/tsutil/bus.go`: `Bus` (`Run`, `publish`, `watch`, `watchOnce`, `SetRunning`, `run`, `fire`, `signals`, `Latest`, `Online`, `Next`, `WaitBrowseURL`), `busSignal`, `watchState.apply`
- `internal/tsutil/poller.go`: `IPNStatus` (`Online`, `copy`)
- `internal/tsutil/client.go`: `Start`, `Stop`
- `go.mod`: the `tailscale.com` version
