---
name: verify-open-files
description: Model-check Trayscale's GApplication::open file-send workflow — fileArray taking GFile references, openFiles waiting off the main thread for Bus.Online, showSendFiles presenting the Select dialog, pushFile fan-out with WorkSpinner balancing, and releasing every opened GFile on timeout, cancel, or completion — using a TLA+ model whose guard constants are read from the code. Use when a change touches fileArray, unrefFiles, onAppOpen, openFiles, or showSendFiles in internal/ui/app.go, pushFile in internal/ui/io.go, Select in internal/ui/dialogs.go, spin or stopSpin, or when running /verify-open-files.
---

# Verify open files

The model in `model/OpenFiles.tla` checks Trayscale's `GApplication::open` workflow: two concurrent `open` invocations each taking ownership of two `GFile`s via `fileArray`, waiting off the main thread on `Bus.Online`, delivering the result via `IdleAdd` to `showSendFiles` (or `unrefFiles` on timeout/cancel), presenting the `Select` peer dialog, fanning out `pushFile` goroutines under a `sync.WaitGroup` with `spin`/`stopSpin`, and releasing every `GFile` once all pushes complete.

## Run it

From the repo root:

```bash
.agents/skills/verify-open-files/scripts/check-open-files
```

It needs Java 11 or newer, `perl`, and `curl`. The first run downloads `tla2tools.jar` 1.7.4 to `~/.cache/trayscale/` and checks its sha256. Set `TLA2TOOLS_JAR` to use another copy. A run takes about 9 seconds. Use `--only <property>` to check one property alone.

Output and counterexamples go to `.agents/skills/verify-open-files/out/`.

## What it checks

| Property | Plain meaning | Harm when broken |
|---|---|---|
| `NoUseAfterFree` | No `pushFile` goroutine reads a `GFile` whose reference count has reached zero, and `unrefFiles` never unrefs a zero-ref object. | Memory corruption or segfault during file transfer. |
| `NoFileRefLeak` | Once an open workflow finishes (via wait error, no targets, cancel, or all pushes finishing) and `IdleAdd` drains, every opened `GFile` has refcount 0. | Leaked `GFile` objects every time files are opened or cancelled. |
| `NoDialogBeforeOnline` | `showSendFiles` only opens a peer picker dialog after `Bus.Online` returned an online status. | Dialog opens with an empty or stale peer list while disconnected. |
| `SpinnerBalanced` | Once all pushes and `IdleAdd` callbacks drain, `App.spinnum` returns to 0 (and never goes negative). | The work spinner stays stuck spinning forever after transfers finish, or hides while another transfer is still running. |
| `PushesMatchSelection` | Files are pushed if and only if the user selected a target peer; cancelling the dialog starts zero pushes. | Cancelling the dialog still sends files, or confirming drops files. |

## Read the result

- `PASS` lists every property that held in every reachable state.
- `FAIL <property>` means a break; open the named `.out` file to read the shortest counterexample trace.
- `TOOL ERROR` means TLC did not finish; inspect the `.out` file.

Read every result with the `/statechart` skill to turn a violation into its shortest path in plain words or inspect the reachable state graph.

## Real bug or modeling error

The script prints `code facts` first, extracted by regexes in `scripts/check-open-files`:

| Constant | TRUE when the code has | Property that fails without it |
|---|---|---|
| `FileArrayRefs` | `fileArray` calls `gutil.Obj(f).Ref()` for each opened `GFile` | `NoUseAfterFree` |
| `OpenWaitsOnline` | `onAppOpen` passes `a.bus.Online` to `openFiles`, which waits before `IdleAdd(showSendFiles)` | `NoDialogBeforeOnline` |
| `GiveUpUnrefsFiles` | `openFiles` calls `unrefFiles(files)` when `online(wait)` returns an error | `NoFileRefLeak` |
| `WaitGroupBeforeUnref` | `showSendFiles` fans out `pushFile` in `wg.Go` and runs `IdleAdd(unrefFiles)` only after `wg.Wait()` | `NoUseAfterFree`, `NoFileRefLeak` |
| `PushCallsStopSpin` | `pushFile` pairs `a.spin()` with `defer a.stopSpin()` | `SpinnerBalanced` |
| `CancelPassesNil` | `Select.Show` passes `nil` to the callback when response is not `"select"` | `PushesMatchSelection`, `NoFileRefLeak` |

## Where the model comes from

| Model action | Code |
|---|---|
| `AppOpen` | `GApplication::open` calling `fileArray` (`internal/ui/app.go:335-363`) and `onAppOpen` / `openFiles` (`app.go:649-676`) |
| `OnlineReturns`, `OnlineFails` | `Bus.Online` completing or timing out (`app.go:660-675`) |
| `MainRunIdle` | `gutil.IdleAdd` delivering `showSendFiles`, `unrefFiles`, `spin`, or `stopSpin` |
| `DialogSelect`, `DialogCancel` | `Select[tailcfg.NodeView].Show` callback (`internal/ui/dialogs.go`, `app.go:678-705`) |
| `PushStart`, `PushDone` | `wg.Go(func() { a.pushFile(...) })` (`app.go:697-703`, `internal/ui/io.go:10-45`) |
| `WaitGroupFinishes` | `go func() { wg.Wait(); gutil.IdleAdd(func() { unrefFiles(files) }) }()` (`app.go:701-704`) |

## Bounds and assumptions

- Up to 2 concurrent `GApplication::open` workflows, 2 files each, 1 bus online/offline flip, and 1 push failure.
- `showSendFiles` with no eligible file targets immediately unrefs the files (modeled via `DialogCancel` / empty-target path).
- `Bus.Online`'s own subscribe-before-check race is verified separately in `/verify-connection`.

## Findings

None on current `master`; all 5 properties pass.

## Coverage

Sync commit: `5f34a54`

- `internal/ui/app.go`: `fileArray`, `unrefFiles`, `onAppOpen`, `openFiles`, `showSendFiles`, `spin`, `stopSpin`
- `internal/ui/io.go`: `pushFile`
- `internal/ui/dialogs.go`: `Select.Show`
