---
name: verify-gobject-lifecycle
description: Check the lifecycle of Go-backed GObject widget subclasses in internal/gobj, Class[T] registration, init with template children, the instances map, one Dispose despite re-entrant dispose, finalize, New's reference handling, and Lookup, with a Go harness that explores every sequence of making, parenting, early disposing, destroying, and dropping instances against the real code. Use when a change touches Widget, WidgetSpec, Class, register, init, dispose, finalize, New, lookup, Lookup, Base, or Disposer in internal/gobj/gobj.go, or when running /verify-gobject-lifecycle.
---

# Verify the gobj.Class lifecycle

Each Go-backed widget type is a `gobj.Class[T]`, registered with GObject on first use. Its instance init builds the template, fills `T`'s child fields with borrowed template children, and adds the instance to the class's `instances` map, which `Lookup` reads. GObject may call dispose more than once, so `dispose` latches `disposed` and runs the `Disposer` only the first time, while template children are still alive, then chains to the parent. `finalize` removes the instance from the map. `New` hands the caller one strong, non-floating reference, sinking a floating instance or adding a reference to a window whose init sank itself.

The Go harness in `harness/fv_class_test.go` runs in package `gobj` with its own row class on `AdwBin`, with a `GtkLabel` template child, and its own window class on `GtkWindow`. It tries every sequence of ten steps up to the bound: making a row with `New` or with `GtkBuilder`, adding the first row to a box and removing it, dropping the caller's reference to either row, running dispose early on an unparented row, making a window, destroying it, and dropping the caller's window reference. It tells finalization by the instance leaving the class's map, because GObject notifies weak references, which `gutil.OnFinalize` uses, from dispose. TLA+ isn't needed: everything runs on the main thread, and the map's mutex only guards against `Lookup` from elsewhere.

## Run it

From the repo root:

```bash
.agents/skills/verify-gobject-lifecycle/scripts/check-gobject-lifecycle
```

It needs Go, GTK 4, and libadwaita; it uses `xvfb-run` when there is no display. It takes a few seconds. `--only PROPERTY` checks one property and stops at its first failure. `MAX_DEPTH` sets the bound (default 7). Output goes to `out/`.

## What it checks

| Property | Plain meaning | Harm when broken |
|---|---|---|
| `TemplateBound` | A new instance's child field holds the template child, with its template value. | Every page crashes on its first widget access. |
| `NewOwnsRef` | `New` and `GtkBuilder` give a non-floating instance. | A parent sinks the caller's reference, and the caller's unref frees a parented widget. |
| `LookupFindsLive` | `Lookup` gives each live instance its own Go value, and nothing for a plain widget. | Handlers act on the wrong page, or a cast of a plain widget succeeds. |
| `DisposeOnce` | `Dispose` runs once per instance, on early dispose or the last unref, and never while it's still owned without one. | A page's cleanup runs twice on freed children, or not at all. |
| `ChildrenAliveInDispose` | `Dispose` sees its template children with their values. | `Dispose` reads a freed child. |
| `FinalizedWhenUnowned` | An instance is finalized exactly when its last owner, the caller, a parent, or GTK's window list, lets go. | A widget is freed in use, or leaks. |
| `InstancesFreed` | The classes' maps hold exactly the live instances. | Every row and page leaks its Go value. |

## Read the result

- `PASS` lists the properties that held after every sequence of steps up to the bound.
- `FAIL <property>` is a new break. The lines under it are the shortest sequence of steps that breaks it.
- `FAIL  crash: …` means the process crashed, usually on a GObject freed while still in use. Read `out/harness/run.out` for the Go stack.
- `TOOL ERROR` means the harness did not build. Read `out/harness/run.out`.
- `covered code changed since sync commit` lists the files below that changed. Recheck the harness against them, then move the sync commit.

## Bounds

Up to `MAX_DEPTH` steps (default 7), with at most two rows and one window. Registration failure and a template child of the wrong type are covered by `TestWrongChildTypePanics`, not here. Trayscale never runs dispose early itself; the step stands in for GObject's documented re-entrant dispose. `gobj.List` is `/verify-list-mirror`'s.

## Break tests

```bash
.agents/fv/run-breaks verify-gobject-lifecycle
```

Each line of `breaks.tsv` changes the real code in a scratch worktree and must make its property fail:

| Break test | Mutation | Must fail |
|---|---|---|
| `new-window-no-ref` | `New` doesn't add a reference to a self-sunk window | `FinalizedWhenUnowned` |
| `new-keeps-sink-ref` | `New` keeps `RefSink`'s extra reference | `FinalizedWhenUnowned` |
| `new-owns-no-sink` | `New` leaves a floating instance instead of sinking it | `NewOwnsRef` |
| `dispose-not-latched` | `dispose` runs the `Disposer` every time | `DisposeOnce` |
| `dispose-parent-first` | `dispose` runs the parent dispose before the `Disposer` | `ChildrenAliveInDispose` |
| `finalize-leaks-map` | `finalize` leaves the instance in the map | `InstancesFreed` |
| `finalize-keeps-instance` | `finalize` leaves the instance in the map | `FinalizedWhenUnowned` |
| `init-no-bind` | `init` doesn't fill the child fields | `TemplateBound` |
| `lookup-wrong-class` | `Lookup` gives a value for any object | `LookupFindsLive` |

`new-window-no-ref` finalizes the window when it is destroyed while the caller still holds it, so `FinalizedWhenUnowned` fails. `dispose-not-latched` runs `Dispose` on every dispose GObject sends, so `DisposeOnce` fails. `dispose-parent-first` frees the Label before `Dispose` runs, so `ChildrenAliveInDispose` fails.

These breaks free an object the harness would otherwise touch, and what touching a freed GObject does depends on the GLib build and the allocator: it can crash, or it can return garbage. So the harness never touches one. `fvRow.Dispose` reads the Label only on the first dispose, and only while a GObject weak pointer says the Label is alive. `finish` drops the caller's reference only while the class still holds the instance, and otherwise reports `FinalizedWhenUnowned` and leaks it. With that, each row fails its property on any GLib instead of crashing on some.

## Findings

None.

## Keep it in step

Sync commit: `a49ed4b`

Move the sync commit only after you confirm, at the new commit, that the harness still describes the code below. The script lists covered files changed since the sync commit. The repo squash merges, so after a PR that moved the sync commit merges, set it to the merge commit on `master`.

- `internal/gobj/gobj.go`: `Base`, `Disposer`, `WidgetSpec`, `instance`, `Class`, `classes`, `Widget`, `typeName`, `GType`, `register`, `init`, `dispose`, `finalize`, `New`, `lookup`, `Lookup`, `live`
