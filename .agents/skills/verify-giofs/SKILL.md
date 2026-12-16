---
name: verify-giofs
description: Model-check the GObject ownership machines in internal/giofs — the two-reference GCancellable from Cancellable, StreamReader and StreamWriter close idempotency, giofs.file open/init/read/readdir/close lifecycle, and dirReader's background goroutine with io.Pipe and ref/unref — using a TLA+ model whose guard constants are read from the code. Use when a change touches internal/giofs/stream.go, internal/giofs/giofs.go, or internal/giofs/reader.go, or when running /verify-giofs.
---

# Verify giofs

The model in `model/GioFS.tla` checks the four GObject reference-ownership machines in `internal/giofs`:

- `cancellable`: `Cancellable(ctx)` taking two references on `gio.Cancellable` (one for the caller, one for `context.AfterFunc`) so concurrent cancellation and `release()` never double-unref, use-after-free, or leak.
- `stream`: `StreamReader.Close()` and `StreamWriter.Close()` closing and unreffing their underlying GIO streams and cancellables.
- `file`: `gioFS.Open` -> `file.init` (including init-error cleanup) -> `Read`/`ReadDir` -> `file.Close` (including repeated closes).
- `dir`: `dirReader` reffing the `GFile` before spawning its tar-writing goroutine, cancelling the `io.Pipe` on context cancellation, and unreffing on goroutine exit.

## Run it

From the repo root:

```bash
.agents/skills/verify-giofs/scripts/check-giofs
```

It needs Java 11 or newer, `perl`, and `curl`. The first run downloads `tla2tools.jar` 1.7.4 to `~/.cache/trayscale/` and checks its sha256. Set `TLA2TOOLS_JAR` to use another copy. A full run takes about 10 seconds. Use `--only <property>` to check one property alone.

Output and counterexamples go to `.agents/skills/verify-giofs/out/`.

## What it checks

| Part | Property | Plain meaning | Harm when broken |
|---|---|---|---|
| `cancellable`, `file`, `dir` | `NoUseAfterFree` | No operation calls a GIO method or `Unref` on a `GObject` whose refcount has reached zero. | Heap use-after-free or crash in C/GLib. |
| all | `NoRefLeak` | Once all goroutines and callers finish closing/releasing, every GObject refcount returns to 0. | Leaked `GCancellable`, `GFile`, or `GInputStream`/`GOutputStream` on every file transfer. |
| `cancellable` | `CancelReachesGIO` | If the context cancels before `release()` stops `AfterFunc`, `c.Cancel()` runs on the live `GCancellable`. | Cancelling a file transfer hangs until GIO times out. |
| `cancellable` | `ReleaseStopsCancel` | If `release()` stops `AfterFunc`, the cancel callback never runs later. | A late callback cancels or unrefs a freed `GCancellable`. |
| `stream` | `ReaderCloseIdempotentInv` | Calling `StreamReader.Close()` more than once is a safe no-op. | Double-`Close` panics or double-unrefs the underlying `GInputStream`. |
| `stream` | `WriterCloseIdempotentInv` | Calling `StreamWriter.Close()` more than once is a safe no-op. | Double-`Close` double-unrefs `GOutputStream` and double-releases `GCancellable` (use-after-free). |
| `file` | `ClosedFileRefuses` | `Read` and `ReadDir` on a closed `file` return `fs.ErrInvalid` without touching nil/freed streams. | Reading a closed `fs.File` panics or touches freed GIO state. |

## Read the result

- `PASS` lists every property that held in every reachable state.
- `FAIL <property>` means a new break; open the `.out` file to inspect the shortest counterexample trace.
- `KNOWN FINDING still present` is expected for `WriterCloseIdempotentInv` below, paired with a passing control check (`WriterCloseIdempotent=TRUE`).
- `FIXED? <property>` means the finding now passes; confirm with a test, then remove it from `KNOWN_FINDINGS` and Findings below.

Read every result with the `/statechart` skill to turn a violation into its shortest path in plain words or inspect the reachable state graph.

## Real bug or modeling error

The script prints `code facts` first, extracted by regexes in `scripts/check-giofs`:

| Constant | TRUE when the code has | Property that fails without it |
|---|---|---|
| `CancellableRefsForAfterFunc` | `Cancellable` calls `c.Ref()` before `context.AfterFunc` | `NoUseAfterFree` |
| `AfterFuncCancels` | `AfterFunc` calls `c.Cancel()` | `CancelReachesGIO` |
| `AfterFuncUnrefs` | `AfterFunc` calls `defer c.Unref()` | `NoRefLeak` |
| `ReleaseCallsStop` | `release` calls `stop()` | `ReleaseStopsCancel`, `NoRefLeak` |
| `ReleaseDropsAfterRef` | `release` calls `c.Unref()` inside `if stop()` | `NoRefLeak` |
| `ReleaseChecksStop` | `release` only drops the `AfterFunc` ref when `stop()` returns true, then drops the caller's ref | `NoUseAfterFree` |
| `ReaderCloseIdempotent` | `StreamReader.Close` returns `nil` when `r.s == nil` | `ReaderCloseIdempotentInv` |
| `ReaderCloseClearsStream` | `StreamReader.Close` sets `r.s = nil` after `r.s.Unref()` | `ReaderCloseIdempotentInv` |
| `WriterCloseIdempotent` | `StreamWriter.Close` returns `nil` when `w.s == nil` (currently `FALSE` on `master`) | `WriterCloseIdempotentInv` |
| `FileInitErrorCloses` | `gioFS.Open` calls `file.Close()` when `file.init` returns an error | `NoRefLeak` |
| `FileCloseDropsGFile` | `file.Close` unrefs and nils `file.file` | `NoRefLeak` |
| `FileCloseIdempotent` | `file.Close` checks and nils `stream`, `children`, and `release` | `NoUseAfterFree` |
| `ClosedFileReturnsInvalid` | `file.Read` and `file.ReadDir` return `fs.ErrInvalid` when stream/children is nil | `ClosedFileRefuses` |
| `DirReaderRefsFile` | `dirReader` calls `ref(file)` before spawning its goroutine | `NoUseAfterFree` |
| `DirReaderUnrefsFile` | `dirReader`'s goroutine calls `defer unref(file)` | `NoRefLeak` |
| `DirReaderCancelsPipe` | `dirReader` registers `context.AfterFunc(ctx, func() { w.Close() })` | `NoRefLeak` |

## Where the model comes from

| Part / Actions | Code |
|---|---|
| `cancellable`: `CtxCancels`, `AfterFuncRuns`, `CallerReleases` | `Cancellable` (`internal/giofs/stream.go:10-35`) |
| `stream`: `StreamCloseOnce`, `StreamCloseAgain` | `StreamReader.Close`, `StreamWriter.Close` (`internal/giofs/stream.go:55-120`) |
| `file`: `FileOpen`, `FileRead`, `FileClose` | `gioFS.Open`, `file.init`, `file.Read`, `file.ReadDir`, `file.Close` (`internal/giofs/giofs.go`) |
| `dir`: `DirStart`, `DirCallerUnrefs`, `DirCtxCancel`, `DirGoroutineExit` | `dirReader` (`internal/giofs/reader.go`) |

## Bounds and assumptions

- Each part models one object instance (`GCancellable`, `StreamReader`/`StreamWriter`, `giofs.file`, or `dirReader`) across all possible interleavings of context cancellation, caller close/unref, and background goroutine completion.
- `go`'s `context.AfterFunc` contract: `stop()` returns `true` iff it prevented the callback from running; if `stop()` returns `false`, the callback has already started or completed.

## Findings

1. **`WriterCloseIdempotentInv` (known finding, `stream`):** `StreamWriter.Close()` (`internal/giofs/stream.go:113-119`), unlike `StreamReader.Close()`, does not check `if w.s == nil { return nil }` and does not nil `w.s` or `w.c` after closing/unreffing. Calling `Close()` twice (as standard with `defer f.Close()` plus an explicit `if err := f.Close()`) calls `w.s.Close`, `w.s.Unref()`, and `w.c()` a second time, double-unreffing both `GOutputStream` and `GCancellable`.

## Coverage

Sync commit: `9519976`

- `internal/giofs/stream.go`: `Cancellable`, `StreamReader`, `StreamWriter`, `NewReader`, `NewWriter`
- `internal/giofs/giofs.go`: `gioFS.Open`, `file.init`, `file.Read`, `file.ReadDir`, `file.Close`
- `internal/giofs/reader.go`: `Reader`, `dirReader`, `ref`, `unref`
