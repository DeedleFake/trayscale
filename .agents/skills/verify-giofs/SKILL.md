---
name: verify-giofs
description: Check the ownership machines in internal/giofs, the two-reference GCancellable from Cancellable, StreamReader, the directory reader's goroutine, and the files gioFS.Open returns, with a Go harness that explores every sequence of context cancellation, reads, and closes against the real code and counts each GObject's references. Use when a change touches Cancellable, StreamReader, StreamWriter, NewReader, NewWriter, Reader, dirReader, gioFS.Open, file.init, file.Close, file.Read, file.ReadDir, ref, or unref in internal/giofs, or when running /verify-giofs.
---

# Verify giofs ownership

`internal/giofs` wraps GIO objects whose references Go code has to drop by hand. `Cancellable(ctx)` makes a `GCancellable` with two references: one for the caller's `release` and one for the `context.AfterFunc` that cancels it when `ctx` is done. `release` drops both if `stop` kept the `AfterFunc` from running, and only its own otherwise. `StreamReader` owns its stream and closes it once, however often `Close` is called. `gioFS.Open` makes a `file` that is a directory, with an enumerator, or a regular file, with a stream, and `Close` releases all of it once. `Reader` on a directory streams a tar from a goroutine that holds its own reference to the directory.

The Go harness in `harness/fv_giofs_test.go` runs the real code on a scratch directory and tries every sequence of eleven steps up to the bound: cancelling the context, `Cancellable` and `release`, `Reader` on a file with reads and closes, `gioFS.Open` on a file and a directory and closing it, and `Reader` on a directory and closing it. It takes two references of its own on each GObject it watches, so one release too many shows as a count instead of freeing the object, and reads the count from the GObject. After each step it waits up to two seconds for `AfterFunc` callbacks and the directory goroutine. TLA+ isn't needed: the only concurrency is `context.AfterFunc`, whose `stop` returns true exactly when the function never runs, so the two orders, release before and after the context is done, are steps the harness takes.

## Run it

From the repo root:

```bash
.agents/skills/verify-giofs/scripts/check-giofs
```

It needs Go and GLib's GIO; no display. It takes about two minutes, most of it waiting for the directory goroutine's last release. `--only PROPERTY` checks one property and stops at its first failure. `MAX_DEPTH` sets the bound (default 6). Output goes to `out/`.

## What it checks

| Property | Plain meaning | Harm when broken |
|---|---|---|
| `NoOverRelease` | No watched object loses a reference the code didn't take, while the code holds it or after. | A GObject is freed while still in use, and Trayscale crashes. |
| `RefsReleased` | Once the code has released an object, it holds no references to it. | Every file sent or saved leaks a stream, a file, or a cancellable. |
| `CancelReachesGIO` | Once the context is done, the `GCancellable` is cancelled and a read fails. | Cancelling a send or a save leaves GIO blocked on a slow file. |
| `ReleaseStopsCancel` | After a release before the context is done, nothing cancels the `GCancellable` later. | The `AfterFunc` cancels a freed object when the context ends. |
| `CloseTwiceIsNoop` | A second `Close` of a `StreamReader` or a `file` does nothing and returns nil. | `net/http` closing a request body that the caller also closes frees the stream twice. |
| `ClosedFileRefuses` | A closed `file`'s `Read` and `ReadDir` return `fs.ErrInvalid`. | Reading a closed file reads from a freed stream. |
| `OpenWhileLive` | While the context is live, `Reader` and `gioFS.Open` succeed, and `Open` gives a directory an enumerator and a file a stream. | Sending a folder or opening a path inside it fails. |

## Read the result

- `PASS` lists the properties that held after every sequence of steps up to the bound.
- `FAIL <property>` is a new break. The lines under it are the shortest sequence of steps that breaks it.
- `FAIL  crash: …` means the process crashed, usually on a GObject freed while still in use. Read `out/harness/run.out` for the Go stack.
- `TOOL ERROR` means the harness did not build. Read `out/harness/run.out`.
- `covered code changed since sync commit` lists the files below that changed. Recheck the harness against them, then move the sync commit.

## Bounds

Up to `MAX_DEPTH` steps (default 6), with one of each object per sequence. Read errors other than cancellation, and the tar's contents (`TestReaderDir` covers them), are not checked. `StreamWriter.Close`, unlike `StreamReader.Close`, is not safe to call twice; its one caller, `saveFile`, calls it once, so the harness doesn't drive `StreamWriter`. A directory goroutine's last release has no signal, so the harness waits 50 milliseconds for it; a slower machine could miss a late extra release there.

## Break tests

```bash
.agents/fv/run-breaks verify-giofs
```

Each line of `breaks.tsv` changes the real code in a scratch worktree and must make its property fail:

| Break test | Mutation | Must fail |
|---|---|---|
| `release-keeps-afterfunc-ref` | `release` doesn't drop the `AfterFunc`'s reference when `stop` succeeds | `RefsReleased` |
| `afterfunc-no-ref` | `Cancellable` doesn't take the `AfterFunc`'s reference | `NoOverRelease` |
| `afterfunc-no-cancel` | the `AfterFunc` doesn't call `Cancel` | `CancelReachesGIO` |
| `release-ignores-stop` | `release` drops both references even when the `AfterFunc` ran | `NoOverRelease` |
| `release-no-stop` | `release` doesn't call `stop` | `ReleaseStopsCancel` |
| `reader-close-keeps-stream` | `StreamReader.Close` doesn't clear its stream | `NoOverRelease` |
| `reader-close-not-idempotent` | `StreamReader.Close` doesn't return early once closed | crash |
| `file-close-keeps-gfile` | `file.Close` doesn't drop its `GFile` | `RefsReleased` |
| `dir-reader-no-ref` | `dirReader` doesn't take its goroutine's reference | `NoOverRelease` |
| `open-dir-as-file` | `file.init` treats a directory as a file and a file as a directory | `OpenWhileLive` |
| `closed-file-reads-eof` | a closed `file`'s `Read` returns `io.EOF` | `ClosedFileRefuses` |

`afterfunc-no-ref` drops the cancellable once too often as soon as `release` runs, and `release-ignores-stop` does it after the context is cancelled. Both fail `NoOverRelease`. `reader-close-not-idempotent` closes a nil stream and crashes.

## Findings

None.

## Keep it in step

Sync commit: `a49ed4b`

Move the sync commit only after you confirm, at the new commit, that the harness still describes the code below. The script lists covered files changed since the sync commit. The repo squash merges, so after a PR that moved the sync commit merges, set it to the merge commit on `master`.

- `internal/giofs/stream.go`: `Cancellable`, `StreamReader`, `NewReader`, `StreamWriter`, `NewWriter`
- `internal/giofs/giofs.go`: `gioFS.Open`, `file` (`init`, `Read`, `ReadDir`, `Close`), `ref`, `unref`
- `internal/giofs/reader.go`: `Reader`, `dirReader`
