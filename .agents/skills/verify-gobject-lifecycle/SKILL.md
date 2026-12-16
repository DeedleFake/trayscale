---
name: verify-gobject-lifecycle
description: Model-check the lifecycle of Go-backed GObject widget subclasses in internal/gobj (Class[T] registration, init with template children, instances map, one-shot Dispose despite re-entrant dispose, finalize, and New reference ownership) and the callback/data registries in internal/gutil (objs handlers/finalizers with weak-ref cleanup, shared callbacks per signal, and data Hold/Release/FreeData), using a TLA+ model whose guard constants are read from the code. Use when a change touches internal/gobj/gobj.go, internal/gutil/dispatch.go, or internal/gutil/data.go, or when running /verify-gobject-lifecycle.
---

# Verify GObject lifecycle

The model in `model/GObjectLifecycle.tla` checks Trayscale's two puregotk / GLib lifetime and callback-bridge machines:

- `class` (`internal/gobj/gobj.go`): `Class[T]` creating a floating or self-sunk `GObject` widget (`New`), binding template children (`init`), tracking live instances in `c.instances`, running `Disposer.Dispose()` at most once before `c.parent.GetDispose()` even across re-entrant `dispose` calls, and deleting from `c.instances` on `finalize`.
- `gutil` (`internal/gutil/dispatch.go`, `internal/gutil/data.go`): `objs` registering at most one `WeakRef(&finalizeNotify)` per GObject, `sharedFor` sharing one puregotk callback per signal/type key so callback slots stay bounded, `Connect` / `ConnectNotify` invoking each handler once per emission, `finalizeNotify` running finalizers once and dropping the `objs` entry, and `Hold` / `Release` / `FreeData` cleaning up `data.m`.

## Run it

From the repo root:

```bash
.agents/skills/verify-gobject-lifecycle/scripts/check-gobject-lifecycle
```

It needs Java 11 or newer, `perl`, and `curl`. The first run downloads `tla2tools.jar` 1.7.4 to `~/.cache/trayscale/` and checks its sha256. Set `TLA2TOOLS_JAR` to use another copy. A full run takes about 5 seconds. Use `--only <property>` to check one property alone.

Output and counterexamples go to `.agents/skills/verify-gobject-lifecycle/out/`.

## What it checks

| Part | Property | Plain meaning | Harm when broken |
|---|---|---|---|
| `class` | `TemplateBound` | Every initialized instance has its template children bound. | Template widget fields are nil and panic when used. |
| `class` | `NewOwnsNonFloatingRef` | `Class.New` returns a live object with refcount >= 1 and a non-floating reference (whether GTK left it floating or self-sunk like `GtkWindow`). | First container `Add` steals Go's reference or leaks a floating reference. |
| `class` | `DisposeOnce` | A widget implementing `Disposer` has `Dispose()` called at most once, even if GTK runs `g_object_run_dispose` multiple times. | Double-unref or double-close inside `Dispose()`. |
| `class` | `ChildrenAliveInDispose` | Template children are still alive when Go's `Dispose()` runs (before parent `dispose` drops template refs). | `Dispose()` crashes dereferencing destroyed template children. |
| `class` | `FinalizedExactlyWhenUnowned` | `finalize` runs iff the object's refcount dropped to 0, and never while a Go or parent owner still holds a reference. | Premature finalization or leaked GObject memory. |
| `class` | `InstancesMatchesLive` | `c.instances` contains the pointer iff the object has been constructed and not yet finalized. | `Lookup` returns stale pointers or misses live widgets; finalized widgets leak Go memory in `c.instances`. |
| `gutil` | `HandlersRunOnce` | Emitting a signal runs each connected Go handler exactly once per emission. | Signals fire twice when two handlers attach to the same object/signal. |
| `gutil` | `FinalizeDropsEntryInv` | When a GObject is finalized, its entry is removed from `objs.m`. | Every destroyed GTK widget leaks its handlers and closures forever in `objs.m`. |
| `gutil` | `FinalizersRunOnce` | Each `OnFinalize` callback runs exactly once when the object finalizes. | Duplicate `WeakRef` registrations run finalizers multiple times (double-unref). |
| `gutil` | `CallbackSlotsBounded` | Connecting multiple handlers on the same signal reuses one shared puregotk callback slot. | Dynamic widget creation exhausts puregotk's fixed callback table and panics. |
| `gutil` | `DataReleased` | Every `Hold` entry for `IdleAdd` or `GDestroyNotify` (`FreeData`) is removed from `data.m` once run or destroyed. | Every `IdleAdd` or `BindModel` leaks closures in `data.m`. |

## Read the result

- `PASS` lists every property that held in every reachable state.
- `FAIL <property>` means a break; open the `.out` file to inspect the shortest counterexample trace.
- `TOOL ERROR` means TLC did not finish; read the `.out` file.

Read every result with the `/statechart` skill to turn a violation into its shortest path in plain words or inspect the reachable state graph.

## Real bug or modeling error

The script prints `code facts` first, extracted by regexes in `scripts/check-gobject-lifecycle`:

| Constant | TRUE when the code has | Property that fails without it |
|---|---|---|
| `NewSinksFloating` | `New` calls `o.RefSink()` when `o.IsFloating()` | `NewOwnsNonFloatingRef` |
| `NewDropsSinkExtraRef` | `New` calls `o.RefSink().Unref()` when needed so floating ref is sunk cleanly | `FinalizedExactlyWhenUnowned` |
| `NewRefsSelfSunk` | `New` calls `o.Ref()` for self-sunk `GInitiallyUnowned` subclasses (like `GtkWindow`) | `FinalizedExactlyWhenUnowned`, `NewOwnsNonFloatingRef` |
| `InitBindsChildren` | `init` binds template child fields onto the Go struct | `TemplateBound` |
| `DisposeLatched` | `dispose` guards with `first := inst != nil && !inst.disposed` and sets `inst.disposed = true` | `DisposeOnce` |
| `DisposeBeforeParent` | `dispose` invokes `d.Dispose()` before chaining to `c.parent.GetDispose()(o)` | `ChildrenAliveInDispose` |
| `FinalizeDeletesInstance` | `finalize` deletes `o.GoPointer()` from `c.instances` | `InstancesMatchesLive` |
| `LookupChecksMap` | `lookup` checks `inst, ok := c.instances[p]` | `InstancesMatchesLive` |
| `WeakRefAddedOnce` | `handlersFor` attaches `WeakRef(&finalizeNotify, 0)` only when creating the `objs.m` entry | `FinalizersRunOnce` |
| `SharedCallbackPerSignal` | `Connect` / `ConnectNotify` use `sharedFor` to reuse one C callback per signal | `CallbackSlotsBounded` |
| `ConnectOncePerObjSig` | `Connect` / `ConnectNotify` skip `g_signal_connect` when `addHandler` returns false (already connected) | `HandlersRunOnce` |
| `FinalizeDropsEntry` | `finalizeNotify` deletes `obj` from `objs.m` | `FinalizeDropsEntryInv` |
| `FinalizeRunsFinalizers` | `finalizeNotify` runs `h.finalizers` | `FinalizersRunOnce` |
| `IdleReleasesData` | `idle` calls `Release[func()](id)()` | `DataReleased` |
| `FreeDataDeletesEntry` | `FreeData` deletes `id` from `data.m` | `DataReleased` |

## Where the model comes from

| Part / Actions | Code |
|---|---|
| `class`: `ClassNew`, `ClassParent`, `ClassUnparent`, `ClassRunDispose`, `ClassGoUnref` | `Class[T]` (`internal/gobj/gobj.go`) |
| `gutil`: `GutilConnect`, `GutilAddFinalizer`, `GutilEmit`, `GutilFinalize`, `GutilIdleAdd`, `GutilIdleRun`, `GutilHoldDestroy`, `GutilFreeData` | `internal/gutil/dispatch.go`, `internal/gutil/data.go` |

## Bounds and assumptions

- `class` models one `Class[T]` instance (floating or self-sunk), up to 7 operations (`MaxOps = 7`), covering parenting, unparenting, explicit `g_object_run_dispose`, re-entrant dispose, and dropping Go's ref in every order.
- `gutil` models one GObject with up to 2 handlers on one signal, 1 finalizer, and `Hold`/`IdleAdd` data slots, up to 5 operations (`MaxOps = 5`).

## Findings

None on current `master`; all 11 properties pass across `class` and `gutil`.

## Coverage

Sync commit: `9519976`

- `internal/gobj/gobj.go`: `Widget`, `WidgetSpec`, `Class`, `register`, `init`, `dispose`, `finalize`, `New`, `lookup`, `Lookup`, `Base`, `Disposer`
- `internal/gutil/dispatch.go`: `Connect`, `ConnectNotify`, `OnFinalize`, `handlersFor`, `addHandler`, `dispatch`, `sharedFor`, `finalizeNotify`
- `internal/gutil/data.go`: `Hold`, `Held`, `Release`, `FreeData`, `IdleAdd`, `TimeoutAdd`
