---
name: verify-autosave
description: Check Trayscale's Taildrop save machine, saving and auto-saving waiting files, remembered auto-save failures, the auto-save folder check, and pending deletes, with the shared TLA+ model of profiles and files and a Go harness that runs the real App.update, maybeAutoSaveFiles, saveFile, deleteSaved, retryPendingDeletes, and pendingDeletes against a fake LocalAPI. Use when a change touches saveFile, deleteSaved, retryPendingDeletes, autoSaveSettings, clearAutoSaveFailures, or maybeAutoSaveFiles in internal/ui/io.go, autoSaving, autoSaveFailed, or autoSaveDirBad on App, internal/ui/pending.go, internal/autosave, Files.Open or Files.Delete, the FileStatus case of App.update, or the self page's save and delete buttons, or when running /verify-autosave.
---

# Verify auto-save

A waiting Taildrop file is saved by hand from the self page or automatically when `taildrop-auto-save` is on and its folder exists. `saveFile` opens the file through `Files.Open`, which checks the profile before and after reading it, writes it, then deletes it through `deleteSaved`. If another profile became current before the delete, `deleteSaved` puts the file in `a.pending`, and `retryPendingDeletes` deletes it when that profile's list comes back with the same name and size. `autoSaving` keeps one save or retry per file name in flight. `autoSaveFailed` stops a failed auto-save from being retried until the file leaves the list or the settings change, and `autoSaveDirBad` logs a missing folder once. Two tools check it:

- The TLA+ model in `.agents/fv/profiles-and-files/` checks saves, auto-saves, deletes, and pending-delete retries against profile switches by other clients and every interleaving of LocalAPI calls with the main thread. `MODEL.md` there describes the model, its code facts, and its bounds. This skill owns its save and delete properties.
- The Go harness in `harness/fv_autosave_test.go` runs the real `App.update` for each file list, with `maybeAutoSaveFiles`, `saveFile`, `deleteSaved`, `retryPendingDeletes`, and `pendingDeletes`, against a fake LocalAPI on a socket that `harness/pkg/internal/tsutil/fv_socket.go` points `tsutil` at. Its tailscaled has two profiles, A and B, that can each have the file `x` waiting. It tries every sequence of arrivals, files taken by other clients, profile switches, a file resent under the same name and size, reads that fail, a delete that lands after a switch, and the auto-save folder going away and coming back, up to the bound. After each step it waits until no save is in flight and the main loop is idle. The model doesn't cover failures or the folder, so the harness does.

## Run it

From the repo root:

```bash
.agents/skills/verify-autosave/scripts/check-autosave
```

It needs Go, GTK 4, `glib-compile-schemas`, and for the model Java 11 or newer, `perl`, and `curl` (see `MODEL.md`). Without a display it runs the harness under `xvfb-run`. The model's `autosave` and `returns` runs take most of the time, several minutes on 8 cores, and the harness about five minutes. `--only PROPERTY` checks one property. `--run RUN` runs one model run and skips the harness. `MAX_DEPTH` sets the harness bound (default 5). Output goes to `out/`.

## What it checks

From the model:

| Property | Plain meaning | Harm when broken |
|---|---|---|
| `NoWrongDelete` | Deleting or saving a file from the list, auto-saving one from `a.waiting`, or retrying a pending delete deletes it from the profile that list came from. | You delete another account's file, which can't be undone. |
| `NoUncheckedWrongDelete` | Every wrong delete passed `Files.Delete`'s profile check: the switch landed between the check and the name-only delete, the one window LocalAPI leaves open. | A delete acts on a stale list for longer than a LocalAPI round trip, such as a whole auto-save copy. |
| `NoWrongSave` | A save, by hand or automatic, only writes a file read from the profile of the list it was picked from. | You save another account's file under this account's name. |
| `SavedFilesCleared` | Once the current profile's list is applied and everything has landed, no file saved from that profile is still waiting in it. | A file you saved stays in the incoming list after a switch, and auto-save saves it again. |
| `FileOpsOffMainThread` | No file save or delete runs a LocalAPI call on the GTK main thread. | The window freezes until tailscaled answers, up to 30 seconds. |

From the harness:

| Property | Plain meaning | Harm when broken |
|---|---|---|
| `AutoSaveEachWaitingFile` | With auto-save on and the folder there, a list with `x` waiting saves it and deletes it, or leaves it for a pending delete. | Files pile up in the incoming list with auto-save on. |
| `FailureScopedToProfile` | A failed auto-save of `x` in one profile doesn't stop `x` in the other profile from being saved. | See Findings. |
| `FailedSaveNotRetried` | After an auto-save of `x` failed, later lists with `x` still waiting don't read it again. | Every poll retries the same broken file and logs an error. |
| `PendingKeptOnSwitch` | A save whose delete lands after a switch still wrote the file, and leaves it waiting in its own profile for a pending delete. | The saved file is lost or deleted from the wrong account. |
| `PendingRetried` | When the profile of a pending delete comes back with that file still waiting, the retry deletes it. | The saved file stays waiting, and auto-save saves it a second time. |
| `PendingDeletesOnlySaved` | A pending-delete retry only deletes the arrival that was saved. | See Findings. |
| `PendingNotWrong` | Every delete the harness records names the list's profile, including a save whose delete skipped its profile check. | Another profile's file is deleted. |
| `DirMissingSavesNothing` | With the auto-save folder missing, a list reads, writes, and deletes nothing, other than a pending delete. | Files are deleted without being saved, or reads fail into `autoSaveFailed`. |
| `DirBadLoggedOnce` | A missing folder is logged on the first list pushed while it is missing, and again only after a list is pushed with the folder present. | The log fills with the same error on every poll, or a missing folder is never logged. |

## Read the result

- `PASS` lists the properties that held. For the model, in every reachable state of that run. For the harness, after every sequence of steps up to the bound.
- `FAIL <property>` is a new break. For the model, open the `.out` file it names and read it with `/statechart`. For the harness, the lines under it are the shortest sequence of steps that breaks it.
- `KNOWN FINDING still present` is expected for the findings below and in `MODEL.md`. The check exits 0 when only those fail.
- `PASS ... with <overrides>` is the other half of a model finding: with its cause removed, the property holds.
- `FIXED? <property> now passes` means a known finding is gone. Confirm the fix with a test, then remove the finding here, from `MODEL.md` or `fvSaveKnown`, and from the known list. The check exits 1 until you do.
- `TOOL ERROR` means a tool did not finish: TLC, or a harness that skipped or did not build. Read the file it names.
- `covered code changed since sync commit` lists the files below that changed. Recheck the model and harness against them, then move the sync commit.

## Bounds

The harness explores up to `MAX_DEPTH` steps (default 5) from nine operations, with one file name and two profiles. The fake LocalAPI answers at once, and the harness waits for each save to finish, so it checks the bookkeeping across lists, not races between a save and a switch; the model covers those. A list is pushed only when it changed or a switch reset `Files`, as `push` does. Not covered by either tool: `clearAutoSaveFailures` from a settings change, the preferences dialog rolling `taildrop-auto-save` back when the folder prompt is cancelled, `pendingDeletes.prune` and the state file (`pending_test.go` covers loading and saving), and `autosave.UniquePath`. The model's bounds are in `MODEL.md`.

## Break tests

```bash
.agents/fv/run-breaks verify-autosave
```

Each line of `breaks.tsv` changes the real code in a scratch worktree and must make its property fail:

| Break test | Mutation | Must fail |
|---|---|---|
| `failures-forgotten` | a failed auto-save isn't stored in `autoSaveFailed` | `FailedSaveNotRetried` |
| `failures-kept` | `autoSaveFailed` keeps names that left the list | `AutoSaveEachWaitingFile` |
| `no-pending` | `deleteSaved` doesn't add the file to `a.pending` | `PendingRetried` |
| `dir-logged-always` | the missing folder is logged on every list | `DirBadLoggedOnce` |
| `dir-not-logged` | a missing folder sets `autoSaveDirBad` and writes no error | `DirBadLoggedOnce` |
| `dir-ignored` | `maybeAutoSaveFiles` saves without `autosave.DirOK` | `DirMissingSavesNothing` |
| `model-open-unchecked` | `Files.Open` doesn't check the profile before reading | `NoWrongSave` |
| `model-delete-unchecked` | `Files.Delete` doesn't check the profile | `NoUncheckedWrongDelete` |
| `delete-skips-profile` | `Files.Delete` doesn't check the profile | `PendingKeptOnSwitch` |
| `delete-unchecked-wrong` | `Files.Delete` doesn't check the profile | `PendingNotWrong` |
| `model-save-skips-delete` | `Files.Delete` returns without `deleteWaitingFile` | `SavedFilesCleared` |
| `model-autosave-on-main` | `maybeAutoSaveFiles` runs `saveFile` on the main thread | `FileOpsOffMainThread` |

`NoWrongDelete` has no break test of its own. It fails on the current code in every run with a switch (see `MODEL.md`), and holds trivially without one, so `NoUncheckedWrongDelete` is the half a broken check can make fail. `SavedFilesCleared` fails on the current code in `returns`. `model-save-skips-delete` checks it on `autosave`, where the unmutated model holds, by dropping `deleteWaitingFile`. That break does not catch a pending add that is queued only after `Refresh` has pushed the list and the main thread has applied it. The failed profile check still does that `Refresh` and the `a.pending.add` idle in one step, so removing `a.pending.add` on a run the model already fails does not show that path. The harness break `no-pending` covers the same `a.pending.add` call through `PendingRetried`.

## Findings

The model's findings on saves and deletes are in `MODEL.md`: a switch between `Files.Delete`'s check and the delete, and a switch there and back within one check. LocalAPI keys both by name in the current login's directory, so the code can't close them. The harness found two more, both from keeping state by file name or by name and size:

**A failed auto-save in one profile stops the same name in the other** (`FailureScopedToProfile`). `autoSaveFailed` is keyed by file name only. Reading `x` fails in A, so `x` is stored. Another client switches to B, which also has `x` waiting. `maybeAutoSaveFiles` drops only names that left the current list, and `x` is in B's list, so B's `x` is skipped until it leaves B's list or the settings change. The harness's shortest path is a failing read, `x` arriving in A, and a switch to B. Reading `maybeAutoSaveFiles` confirms the key has no profile.

**A pending delete can delete a file nobody saved** (`PendingDeletesOnlySaved`). A save of `x` from A writes it, then its delete lands after a switch to B, so `x` goes into `a.pending`. While A isn't current, `x` is taken and sent again under the same name and size. When A's list comes back, `pendingDeletes.take` matches by profile, name, and size, so `retryPendingDeletes` deletes the new `x`, which was never saved. The harness found it, and reading `take` and `retryPendingDeletes` confirms they compare `apitype.WaitingFile` values only. LocalAPI gives names and sizes only, so a fix has to save the file again or drop the retry, not compare more fields.

## Keep it in step

Sync commit: `9519976`

Move the sync commit only after you confirm, at the new commit, that the model's save and delete actions, the code facts, and the harness still describe the code below. The script lists covered files changed since the sync commit. The repo squash merges, so after a PR that moved the sync commit merges, set it to the merge commit on `master`.

- `internal/ui/io.go`: `saveFile`, `deleteSaved`, `retryPendingDeletes`, `autoSaveSettings`, `clearAutoSaveFailures`, `maybeAutoSaveFiles`
- `internal/ui/pending.go`: `pendingDeletes` (`add`, `take`, `prune`)
- `internal/ui/app.go`: the `FileStatus` case of `App.update`, `autoSaving`, `autoSaveFailed`, `autoSaveDirBad`
- `internal/ui/selfpage.go`: the save and delete buttons in `fileRow`
- `internal/autosave/autosave.go`: `Enabled`, `DirOK`, `Files`, `UniquePath`
- `internal/tsutil/files.go`: `Files.Open`, `Files.Delete`, `checkProfile`
- `internal/tsutil/client.go`: `getWaitingFile`, `deleteWaitingFile`, `currentProfile`
- `go.mod`: the `tailscale.com` version
