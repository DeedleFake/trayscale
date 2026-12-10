---
name: verify-profiles
description: Check Trayscale's profile list machine, Profiles and its fetchLoop, with the shared TLA+ model of profiles and files and a Go harness that runs the real fetchLoop. Use when a change touches Profiles, profilesTriggers, kick, fetchLoop, await, retryDelay, or maxRetries in internal/tsutil/sources.go, the profile drop-down or its refreshes in internal/ui/mainwindow.go, the tray's Switch account submenu, OnProfileSwitch, or OnAccountsOpen, or the ProfileStatus case of App.update, or when running /verify-profiles.
---

# Verify profiles

`Profiles` keeps the tray's `Switch account` submenu and the window's profile drop-down in step with tailscaled. Its `fetchLoop` fetches the profile list once for each batch of bus signals in `profilesTriggers` or `Refresh` calls, and retries a failed fetch with a doubling delay up to `maxRetries` times. Two tools check it:

- The TLA+ model in `.agents/fv/profiles-and-files/` checks what the tray and the window show across switches, other clients, and the main thread. `MODEL.md` there describes the model, its code facts, and its bounds. This skill owns its profile properties.
- The Go harness in `harness/fv_fetchloop_test.go` runs the real `fetchLoop` with a fetch function that blocks until the harness answers. It tries every sequence of signals inside and outside the mask, `Refresh` calls, and fetch results up to the bound, waiting for the loop to settle after each step. The model doesn't time retries, so the harness covers them.

## Run it

From the repo root:

```bash
.agents/skills/verify-profiles/scripts/check-profiles
```

It needs Go, and for the model Java 11 or newer, `perl`, and `curl` (see `MODEL.md`). The model's `profiles` run takes about a minute on 8 cores and the harness about 15 seconds. `--only PROPERTY` checks one property. `--run profiles` runs only the model. `MAX_DEPTH` sets the harness bound (default 9). Output goes to `out/`.

## What it checks

From the model:

| Property | Plain meaning | Harm when broken |
|---|---|---|
| `ProfilesSettle` | Once nothing is in flight, the tray and the window's drop-down show the current profile and every profile that exists, unless another client changed a profile that isn't current and you haven't opened a profile list since. | You see the wrong account as active, or switch to an account that no longer exists. |
| `FailedTraySwitchNotifies` | Every failed switch from the tray shows a `Switch account` notification. | A tray switch fails silently and you think you're on the other account. |
| `SwitchOffMainThread` | No profile switch runs a LocalAPI call on the GTK main thread. | The window freezes until tailscaled answers, up to 30 seconds. |

From the harness:

| Property | Plain meaning | Harm when broken |
|---|---|---|
| `OneFetchPerBatch` | Once the loop waits, every signal in the mask and every `Refresh` since the last fetch started has been answered by a fetch. | A profile change stays off screen until the next unrelated signal. |
| `NoFetchWithoutCause` | Every fetch follows a signal in the mask, a `Refresh`, or a due retry since the last one. | Signals outside the mask, such as engine updates every two seconds, turn into LocalAPI polling. |
| `RetriesStop` | A failed fetch is retried at most `maxRetries` times in a row. | A lasting failure, such as being denied access, polls tailscaled forever. |
| `RetryNeedsFailure` | Each failure up to `maxRetries` in a row arms a retry, counting from the last success. | A failure after an earlier run of failures gets no retry, so the list stays stale. |

## Read the result

- `PASS` lists the properties that held. For the model, in every reachable state of that run. For the harness, after every sequence of steps up to the bound.
- `FAIL <property>` is a new break. For the model, open the `.out` file it names and read it with `/statechart`. For the harness, the lines under it are the shortest sequence of steps that breaks it.
- `KNOWN FINDING still present` is expected for the findings below. The check exits 0 when only those fail.
- `FIXED? <property> now passes` means a known finding is gone. Confirm the fix with a test, then remove the finding here and from the known list. The check exits 1 until you do.
- `TOOL ERROR` means a tool did not finish: TLC, or a harness that skipped or did not build. Read the file it names.
- `covered code changed since sync commit` lists the files below that changed. Recheck the model and harness against them, then move the sync commit.

## Bounds

The harness explores up to `MAX_DEPTH` steps (default 9) from six operations: a signal in `profilesTriggers`, a signal outside it, `Refresh`, a fetch that succeeds, one that fails with its retry not due (`retryBase` is an hour), and one that fails with its retry due at once (`retryBase` is 0). `maxRetries` + 1 failures in a row need more than 9 steps only when signals come between them, and the fingerprint keeps the longest run of failures before a success so that a loop that forgot to reset its count is not merged with one that never failed. The model's bounds are in `MODEL.md`.

## Break tests

```bash
.agents/fv/run-breaks verify-profiles
```

Each line of `breaks.tsv` changes the real code in a scratch worktree and must make its property fail:

| Break test | Mutation | Must fail |
|---|---|---|
| `retry-forever` | `retryDelay` never stops: `if n < 1 \|\| n > maxRetries` becomes `if n < 1` | `RetriesStop` |
| `keep-failures` | `fetchLoop` keeps its failure count after a success | `RetryNeedsFailure` |
| `any-signal-fetches` | `await` counts every signal as one in `mask` | `NoFetchWithoutCause` |
| `drop-await-signal` | `await` drops `got \|= s.c` on the signal it waited for | `OneFetchPerBatch` |
| `no-state-trigger` | `profilesTriggers` loses `changeState` | `ProfilesSettle` |
| `no-dropdown-refresh` | `NewMainWindow` drops `onDropDownPopup(win.ProfileDropDown, app.profiles.Refresh)` | `ProfilesSettle` |
| `silent-tray-switch` | a failed tray switch logs but sends no `Switch account` notification | `FailedTraySwitchNotifies` |
| `model-dropdown-switch-on-main` | the drop-down's `selected-item` handler switches on the main thread | `SwitchOffMainThread` |

## Findings

None. The profile properties hold in the model and the harness.

## Keep it in step

Sync commit: `def02eb`

Move the sync commit only after you confirm, at the new commit, that the model's profile actions, the code facts, and the harness still describe the code below. The script lists covered files changed since the sync commit. The repo squash merges, so after a PR that moved the sync commit merges, set it to the merge commit on `master`.

- `internal/tsutil/sources.go`: `Profiles`, `profilesTriggers`, `kick`, `fetchLoop`, `retryDelay`, `maxRetries`, `await`
- `internal/tsutil/bus.go`: `Bus.signals`, `fire`, `busSignal`
- `internal/tsutil/client.go`: `getProfileStatus`, `switchProfile`
- `internal/ui/app.go`: the `ProfileStatus` case of `App.update`, `onAppActivate`, `OnProfileSwitch`, `OnAccountsOpen`
- `internal/ui/mainwindow.go`: the drop-down's `selected-item` handler, `onDropDownPopup`, `onWindowActive`
- `internal/tray/tray.go`: `SetProfiles`, `SetActiveProfile`
