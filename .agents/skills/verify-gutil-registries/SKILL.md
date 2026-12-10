---
name: verify-gutil-registries
description: Check the two callback registries in internal/gutil, objs (signal handlers and finalizers per GObject, dropped through one weak-reference notify) and data (Go values held for GLib user data), with a Go harness that explores every sequence of connections, emissions, finalization, IdleAdd calls from any goroutine, main loop runs, and custom sorters against the real code. Use when a change touches Connect, ConnectNotify, OnFinalize, handlersFor, addHandler, handlers, dispatch, sharedFor, finalizeNotify, Hold, Held, Release, FreeData, IdleAdd, TimeoutAdd, Async, AsyncCallback, or NewCustomSorter in internal/gutil, or when running /verify-gutil-registries.
---

# Verify the gutil registries

purego has a fixed number of callback slots, so `internal/gutil` never makes a callback per connection. `Connect` and `ConnectNotify` add the Go handler to the emitting object's entry in `objs` and connect one shared callback per signal the first time; the shared callback looks up the emitter's handlers and runs them in the order they were added. The first entry for an object takes one weak reference, and its notify deletes the entry and runs the `OnFinalize` functions. `data` holds Go values under IDs that GLib passes back as user data: `IdleAdd` and `Async` release theirs when they run, and `NewCustomSorter` releases its comparison through `FreeData` when the sorter is destroyed.

The Go harness in `harness/fv_registries_test.go` runs in package `gutil` and drives two real `GSimpleAction`s per sequence, made fresh each time. It tries every sequence of thirteen steps up to the bound: two activate handlers on A, one on B, an `enabled` notify handler and a finalizer on A, activating A and B, flipping A's `enabled`, finalizing A, `IdleAdd` from the main thread and from another goroutine, running the main loop, and making and dropping a custom sorter. The registries are package globals, so it compares their sizes with the start of each sequence, and it counts free purego slots with `FreeCallbackSlots` after each one. TLA+ isn't needed: every registry is behind one mutex, and the only cross-goroutine step, `IdleAdd`, is a step the harness takes.

## Run it

From the repo root:

```bash
.agents/skills/verify-gutil-registries/scripts/check-gutil-registries
```

It needs Go and GTK; it uses `xvfb-run` when there is no display. It takes a few seconds. `--only PROPERTY` checks one property and stops at its first failure. `MAX_DEPTH` sets the bound (default 8). Output goes to `out/`.

## What it checks

| Property | Plain meaning | Harm when broken |
|---|---|---|
| `HandlersRunInOrder` | Activating an object or changing its property runs exactly that object's handlers for that signal, once each, in the order they were connected. | A click runs another widget's handler, a handler twice, or none. |
| `FinalizersRunOnce` | Finalizing an object runs each of its `OnFinalize` functions once. | A page's cleanup never runs, or runs twice. |
| `FinalizeDropsEntry` | A finalized object has no entry left in `objs`. | Every finalized widget leaks its handlers, and a new object at the same address gets them. |
| `IdleRunsOnceInOrder` | Each `IdleAdd` function, from any goroutine, runs once on the next main loop run, in the order queued. | A UI update is lost, repeated, or applied out of order. |
| `DataReleased` | `data` holds only the `IdleAdd` functions still waiting; a run function or a destroyed sorter leaves nothing behind. | Every idle call or sorter leaks its closure and what it captures. |
| `CallbackSlotsBounded` | After warm-up, no sequence uses up a purego callback slot. | After enough connections, purego runs out of slots and Trayscale panics. |

## Read the result

- `PASS` lists the properties that held after every sequence of steps up to the bound.
- `FAIL <property>` is a new break. The lines under it are the shortest sequence of steps that breaks it.
- `TOOL ERROR` means the harness did not build. Read `out/harness/run.out`.
- `covered code changed since sync commit` lists the files below that changed. Recheck the harness against them, then move the sync commit.

## Bounds

Up to `MAX_DEPTH` steps (default 8), on two objects and two signals, `activate` and `notify::enabled`. `dispatch` stopping at the first handler that returns true is not checked: neither signal returns a value. `TimeoutAdd` shares `IdleAdd`'s `idle` callback and `Async` is `Hold` with `AsyncCallback` doing the `Release`, but neither is driven: `Async`'s only callers are file dialogs. A handler that connects or finalizes during an emission is not tried.

## Break tests

```bash
.agents/fv/run-breaks verify-gutil-registries
```

Each line of `breaks.tsv` changes the real code in a scratch worktree and must make its property fail:

| Break test | Mutation | Must fail |
|---|---|---|
| `finalize-keeps-entry` | `finalizeNotify` doesn't delete the entry | `FinalizeDropsEntry` |
| `finalizers-skipped` | `finalizeNotify` doesn't run the finalizers | `FinalizersRunOnce` |
| `handlers-prepended` | `addHandler` puts a new handler first | `HandlersRunInOrder` |
| `connect-every-handler` | `Connect` connects the shared callback for every handler | `HandlersRunInOrder` |
| `handlers-by-key-only` | the shared callback runs every object's handlers for the signal | `HandlersRunInOrder` |
| `shared-per-connect` | `sharedFor` makes a new callback every time | `CallbackSlotsBounded` |
| `idle-keeps-data` | `idle` reads its function without releasing it | `DataReleased` |
| `idle-runs-twice` | `idle` calls its function twice | `IdleRunsOnceInOrder` |
| `freedata-noop` | `FreeData` doesn't delete the entry | `DataReleased` |
| `notify-new-callback` | `ConnectNotify` passes a new function to `glib.NewCallback` | `CallbackSlotsBounded` |

## Findings

None.

## Keep it in step

Sync commit: `9519976`

Move the sync commit only after you confirm, at the new commit, that the harness still describes the code below. The script lists covered files changed since the sync commit. The repo squash merges, so after a PR that moved the sync commit merges, set it to the merge commit on `master`.

- `internal/gutil/dispatch.go`: `objs`, `finalizeNotify`, `handlersFor`, `OnFinalize`, `addHandler`, `handlers`, `shared`, `sharedFor`, `Connect`, `dispatch`, `ConnectNotify`
- `internal/gutil/data.go`: `data`, `Hold`, `Held`, `Release`, `FreeData`, `idle`, `IdleAdd`, `TimeoutAdd`, `AsyncCallback`, `Async`, `NewCustomSorter`
- `internal/gutil/slots.go`: `FreeCallbackSlots`
