---
name: verify-open-files
description: Check Trayscale's GApplication::open file-send workflow, onAppOpen and openFiles waiting off the main thread for an online status, showSendFiles with its Select dialog, the pushFile fan-out with its work spinner, and the release of the opened GFiles, with a Go harness that explores every sequence of opens, the wait returning or timing out, dialog answers, and pushes finishing against the real code, with pushes going to a fake LocalAPI. Use when a change touches fileArray, unrefFiles, onAppOpen, openFiles, or showSendFiles in internal/ui/app.go, pushFile in internal/ui/io.go, Select in internal/ui/dialogs.go, spin or stopSpin, or tsutil.PushFile, or when running /verify-open-files.
---

# Verify sending opened files

Opening files with Trayscale, from a file manager or the command line, emits `GApplication::open`. `fileArray` takes a reference to each `GFile`, and `onAppOpen` hands them to `openFiles`, which waits on a goroutine for up to 30 seconds for `Bus.Online` to return a status. If the wait fails, it releases the files and tells the user. Otherwise `showSendFiles` shows a Select dialog of the peers that take files. Select pushes each file to the chosen peer on its own goroutine through `pushFile`, which counts itself in the work spinner with `spin` and `stopSpin`, and a waiter releases the files on the main thread once every push is done. Cancel releases them at once.

The harness in `harness/fv_open_test.go` calls `fileArray` on a C array of the opened `GFile`s, the way the `ConnectOpen` handler does, drops the caller's references, then calls the real `openFiles` with a wait it controls in place of `Bus.Online`. It finds the dialog among GTK's toplevels, selects a row and clicks Select or Cancel as the user does, and holds each push at a fake LocalAPI until a step lets it finish. `harness/pkg/internal/tsutil/fv_socket.go` points `tsutil`'s LocalAPI client at that socket. It counts each file's finalization with `track`, so a released file is one whose last reference is gone. TLA+ isn't needed: the goroutines meet only through `IdleAdd` and the `WaitGroup`, and each step lets them run until the main loop is idle.

## Run it

From the repo root:

```bash
.agents/skills/verify-open-files/scripts/check-open-files
```

It needs Go, GTK 4, libadwaita, and a display; without one it runs under `xvfb-run`. It takes about a minute. `--only PROPERTY` checks one property and stops at its first failure. `MAX_DEPTH` sets the bound (default 5). Output goes to `out/`.

## What it checks

| Property | Plain meaning | Harm when broken |
|---|---|---|
| `NoDialogBeforeOnline` | The send dialog only shows after the wait returned an online status, and never after it gave up. | The dialog lists no peers, or stale ones, while Tailscale is still starting. |
| `GiveUpReleasesFiles` | When the wait gives up, every opened file is released and the error is logged. | Each open while offline leaks its files. |
| `FilesHeldWhilePushing` | No opened file is released while a push is still running. | A push reads a freed `GFile` and crashes. |
| `FilesReleasedWhenDone` | Once the dialog is answered and every push has finished, every opened file is released. | Each send leaks its files. |
| `SpinnerCountsPushes` | The work spinner's count equals the pushes still running. | The spinner never stops, or stops while files are still sending. |
| `PushesGoToChosenPeer` | Each opened file is pushed once to the peer selected when Select was pressed, and nothing is pushed after Cancel. | Files go to the wrong peer, twice, or not at all. |

## Read the result

- `PASS` lists the properties that held after every sequence of steps up to the bound.
- `FAIL <property>` is a new break. The lines under it are the shortest sequence of steps that breaks it.
- `FAIL  crash` means the process crashed, as when a `GFile` is freed while still in use. Read `out/harness/run.out`.
- `TOOL ERROR` means the harness skipped, so GTK did not start, or did not build. Read `out/harness/run.out`.
- `covered code changed since sync commit` lists the files below that changed. Recheck the harness against them, then move the sync commit.

## Bounds

Up to `MAX_DEPTH` steps (default 5) from eight operations: opening one or two files, the wait returning a status with two peers that take files or timing out, picking the second peer, pressing Select or Cancel, and the next held push finishing. One open at a time: two opens run on separate goroutines with separate files and dialogs and share only the spinner count, which `/verify-connection` checks across all work. When the dialog opens, GTK selects the first row as it focuses the list, so Select with no pick sends to the first peer, and the harness reads the selection from the dialog rather than assuming one. Failed pushes are not explored; `pushFile` logs them and returns through the same `stopSpin` and `WaitGroup`. The notification that the wait gave up isn't checked, because `notify` does nothing in an app that isn't registered, and the harness can't register one without starting the whole app; it checks the log line next to it instead.

## Break tests

```bash
.agents/fv/run-breaks verify-open-files
```

Each line of `breaks.tsv` changes the real code in a scratch worktree and must make its property fail:

| Break test | Mutation | Must fail |
|---|---|---|
| `no-wait` | `openFiles` shows the dialog with an empty status without waiting | `NoDialogBeforeOnline` |
| `give-up-keeps-files` | `openFiles` doesn't release the files when the wait fails | `GiveUpReleasesFiles` |
| `release-before-pushes` | `showSendFiles` releases the files without waiting for the pushes | `FilesHeldWhilePushing` |
| `never-release` | the waiter never releases the files | `FilesReleasedWhenDone` |
| `filearray-no-ref` | `fileArray` does not take a reference, so the caller's release frees the files | `crash` |
| `no-stop-spin` | `pushFile` doesn't call `stopSpin` | `SpinnerCountsPushes` |
| `first-file-only` | `showSendFiles` pushes only the first file | `PushesGoToChosenPeer` |

## Findings

None. Every property holds up to the bound.

## Keep it in step

Sync commit: `def02eb`

Move the sync commit only after you confirm, at the new commit, that the harness still describes the code below. The script lists covered files changed since the sync commit. The repo squash merges, so after a PR that moved the sync commit merges, set it to the merge commit on `master`.

- `internal/ui/app.go`: `fileArray`, `unrefFiles`, `onAppOpen`, `openFiles`, `showSendFiles`, `spin`, `stopSpin`
- `internal/ui/io.go`: `pushFile`
- `internal/ui/dialogs.go`: `Select.Show`, `present`
- `internal/tsutil/client.go`: `PushFile`
