---
name: verify-files-poller
description: Check Trayscale's waiting Taildrop files poller, Files and filesRun, with the shared TLA+ model of profiles and files and a Go harness that runs the real Files.Run against a fake LocalAPI. Use when a change touches Files, filesResets, filesRun (run, check, next, drain, reset, online, push, remember), profileWaitingFiles, arrivedFiles, retryDelay, or maxRetries in internal/tsutil, the FileStatus notices in App.update, or the self page's file list, or when running /verify-files-poller.
---

# Verify the files poller

The IPN bus doesn't report waiting files with fields that aren't deprecated, so `Files` polls LocalAPI for them: a long poll while none wait, a check every `Interval` while some do, a retry with a doubling delay after a failure, up to `maxRetries` in a row, and nothing after Taildrop is off until something changes. A bus reset, such as a profile switch, drops the list and any check in flight. Each list carries the profile read around it and the files that arrived since the last one. Two tools check it:

- The TLA+ model in `.agents/fv/profiles-and-files/` checks the lists and notifications that reach the window across switches, disconnects, arrivals, other clients, and the main thread. `MODEL.md` there describes it. This skill owns its poller properties.
- The Go harness in `harness/fv_filesrun_test.go` runs the real `Files.Run` against a fake LocalAPI on the test socket from `TestMain`. The fake holds each waiting-files request until the harness picks its answer: no files, `a.txt`, a failure whose retry isn't due yet, a failure whose retry is due at once, or Taildrop off. It also calls `Refresh` and fires `changeState` on the bus. After each step it waits until a check is waiting for its answer or the poller is blocked in `filesRun.next`. The model has no failures, so the harness covers retries, the backoff, and Taildrop off.

## Run it

From the repo root:

```bash
.agents/skills/verify-files-poller/scripts/check-files-poller
```

It needs Go, and for the model Java 11 or newer, `perl`, and `curl` (see `MODEL.md`). The model's runs take about twelve minutes on 8 cores, most of it in `autosave`, and are cached in `.agents/fv/profiles-and-files/out/cache/` for the other three skills on the model. The harness takes about 40 seconds. `--only PROPERTY` checks one property, `--run RUN` one model run. `MAX_DEPTH` sets the harness bound (default 8). Output goes to `out/`.

## What it checks

From the model:

| Property | Plain meaning | Harm when broken |
|---|---|---|
| `FilesSettle` | Once `Files` has read the current list, nothing is in flight, and Tailscale is running, an open window's self page lists exactly the files waiting for the current profile, including after another client took one. | Files you could save are missing from the list, or files that are gone are still in it. |
| `FilesWatched` | Whenever `Files` is blocked while online, it either waits for a file to arrive, with none waiting, or has its next check armed. So it reads the list again within `Interval` of any change. | The list stops updating until you delete a file or restart Trayscale. |
| `NoStrayFileNotice` | A `New Incoming File` notification only names a file that arrived in that profile, including the first list after coming back to a profile. | You're told about a file that has been waiting all along, or one from the other account. |
| `NoDuplicateFileNotice` | No arrival gets a second `New Incoming File` notification. | You're told about the same file twice. |
| `NoMissedFileNotice` | Once `Files` has read the current list, nothing is in flight, and Tailscale is running, every file still waiting that arrived after `Files` passed its first list for the profile got a `New Incoming File` notification. | A file arrives and you never hear about it. |
| `NoFilesWhileOffline` | While Tailscale is offline, the App holds no waiting-files list. | See Findings. |

From the harness:

| Property | Plain meaning | Harm when broken |
|---|---|---|
| `FailedCheckPushesNothing` | A failed check passes no list to `New`. | The window drops the files it shows because tailscaled hiccuped. |
| `BackoffStops` | A failed check is retried at most `maxRetries` times in a row, and every retry up to that is armed. | A lasting failure polls LocalAPI forever, or the poller gives up after one failure. |
| `NoTaildropWaits` | After Taildrop is off, the last list passed on is empty, and no check starts until a refresh or a reset. | The window keeps files that can't be saved, or the poller asks again and fails at once in a loop. |
| `CheckOnlyWhenAsked` | Every check follows a refresh, a reset, a due retry, or an empty list's long poll, and once the poller waits, no refresh or reset is left unanswered. | The poller hammers LocalAPI, or a refresh, such as the one after a delete, is lost. |

## Read the result

- `PASS` lists the properties that held. For the model, in every reachable state of that run. For the harness, after every sequence of steps up to the bound.
- `FAIL <property>` is a new break. For the model, open the `.out` file it names and read it with `/statechart`. For the harness, the lines under it are the shortest sequence of steps that breaks it.
- `KNOWN FINDING still present` is expected for the findings below. The check exits 0 when only those fail.
- `FIXED? <property> now passes` means a known finding is gone. Confirm the fix with a test, then remove the finding here and from the known list. The check exits 1 until you do.
- `TOOL ERROR` means a tool did not finish: TLC, or a harness that skipped or did not build. Read the file it names.
- `covered code changed since sync commit` lists the files below that changed. Recheck the model and harness against them, then move the sync commit.

## Bounds

The harness explores up to `MAX_DEPTH` steps (default 8) from seven operations: the five answers above, `Refresh`, and a `changeState` signal. `Interval` is an hour, so its timer never fires, and `Wait` is a minute. The bus publishes `Running` with `WantRunning` before `Run` starts, so the first check's list is always dropped: `drain` sees a published state other than `filesRun.state`'s zero value, resets, and checks again. That costs one extra LocalAPI call at startup and is modeled, not reported. One profile, so `ErrProfileChanged` is left to the model. The fingerprint keeps the longest run of failures before a reset, so that a poller that forgot to reset its count is not merged with one that never failed.

## Break tests

```bash
.agents/fv/run-breaks verify-files-poller
```

Each line of `breaks.tsv` changes the real code in a scratch worktree and must make its property fail:

| Break test | Mutation | Must fail |
|---|---|---|
| `retry-forever` | `run` arms every retry as the first one: `retryDelay(r.failures)` becomes `retryDelay(1)` | `BackoffStops` |
| `push-on-failure` | a failed check pushes an empty list | `FailedCheckPushesNothing` |
| `no-taildrop-keeps-list` | the `ErrNoTaildrop` case pushes nothing, so the last list stays | `NoTaildropWaits` |
| `no-taildrop-polls` | the `ErrNoTaildrop` case arms a timer that fires at once | `NoTaildropWaits` |
| `interval-zero` | a list with files arms the next check at once, not after `Interval` | `CheckOnlyWhenAsked` |
| `no-interval-timer` | a list with files arms no next check | `FilesWatched` |
| `ignore-published-state` | `drain` resets only on a signal in `filesResets`, not on a published state other than `r.state` | `FilesWatched` |
| `model-baseline-noisy` | `push` announces every file of the first list after a reset when `r.seen` has none for its profile | `NoStrayFileNotice` |
| `model-reset-renotifies` | as `model-baseline-noisy`, and `reset` also clears `r.seen` | `NoDuplicateFileNotice` |
| `model-forget-seen` | `reset` clears `r.seen` | `NoMissedFileNotice` |
| `model-self-page-empty` | `SelfPage.init` doesn't fill the file list from `a.waiting` | `FilesSettle` |
| `model-files-ungated` | `run` checks for files while offline instead of resetting, so a list can reach the main thread before the first `Running` | `NoFilesWhileOffline`, in its control |

## Findings

Known findings in the model, described with their paths in `MODEL.md`:

- `NoStrayFileNotice` in `returns`: switching there and back within one check can tag the other profile's list, so a file in it is announced as new.
- `NoMissedFileNotice` in `files` and `switches`: a file sent again under the same name and size within `Interval` gets no notification, as LocalAPI gives only names and sizes.
- `NoFilesWhileOffline` in `files`, `switches`, `autosave`, and `returns`: `Bus.Run` can publish an offline status between `drain` and `push`, so the list reaches `App.update` after the status that cleared `a.waiting` and stays while offline. The self page goes with the offline status, but `maybeAutoSaveFiles` can try to save from the list. `/verify-connection` finds the same race.

The harness properties hold.

## Keep it in step

Sync commit: `def02eb`

Move the sync commit only after you confirm, at the new commit, that the model's `Files` actions, the code facts, and the harness still describe the code below. The script lists covered files changed since the sync commit. The repo squash merges, so after a PR that moved the sync commit merges, set it to the merge commit on `master`.

- `internal/tsutil/files.go`: `Files` (`Run`, `Refresh`), `filesResets`, `filesRun` (`run`, `check`, `next`, `drain`, `reset`, `online`, `push`, `remember`), `profileWaitingFiles`, `arrivedFiles`
- `internal/tsutil/sources.go`: `retryDelay`, `maxRetries`, `retryBase`, `kick`
- `internal/tsutil/client.go`: `waitingFiles`, `currentProfile`, `isNoTaildrop`
- `internal/tsutil/bus.go`: `Bus.publish`, `latest`, `signals`, `fire`
- `internal/ui/app.go`: the `FileStatus` case of `App.update`
- `internal/ui/selfpage.go`: `init`, `UpdateFiles`
- `go.mod`: the `tailscale.com` version
