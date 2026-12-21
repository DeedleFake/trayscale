---
name: verify-autosave
description: Model-check Trayscale's Taildrop auto-save and pending-delete machine — saving and auto-saving waiting files, autoSaving and autoSaveFailed maps, autoSaveDirBad logging, clearAutoSaveFailures on settings changes, pendingDeletes retry and prune, and Preferences folder-cancel rollback — using a TLA+ model whose guard constants are read from the code. Use when a change touches saveFile, deleteSaved, retryPendingDeletes, autoSaveSettings, clearAutoSaveFailures, or maybeAutoSaveFiles in internal/ui/io.go, internal/ui/pending.go, internal/ui/settings.go, internal/autosave, Files.Open or Files.Delete in internal/tsutil/files.go, or the FileStatus case of App.update, or when running /verify-autosave.
---

# Verify auto-save

The model in `model/AutoSave.tla` checks Trayscale's Taildrop auto-save and pending-delete workflows: two Tailscale profiles (`pA`, `pB`) with waiting files, background `saveFile` workers coordinated through `App.autoSaving` and `App.autoSaveFailed`, directory availability (`autoSaveDirBad`), deferred deletes in `pendingDeletes` across profile switches and profile deletions, and the Preferences `Auto-save` switch / folder-chooser rollback. TLC explores every interleaving of background workers, `IdleAdd` callbacks, profile switches, settings changes, and file arrivals/resends within the bounds.

## Run it

From the repo root:

```bash
.agents/skills/verify-autosave/scripts/check-autosave
```

It needs Java 11 or newer, `perl`, and `curl`. The first run downloads `tla2tools.jar` 1.7.4 to `~/.cache/trayscale/` and checks its sha256. Set `TLA2TOOLS_JAR` to use another copy. A full run takes about 20 seconds. Use `--only <property>` to check one property alone, ignoring the known findings list.

Output and counterexamples go to `.agents/skills/verify-autosave/out/`.

## What it checks

| Property | Plain meaning | Harm when broken |
|---|---|---|
| `NoWrongSave` | A save for one profile never copies another profile's file content to disk. | A user gets a file from the wrong Tailscale account saved into their folder. |
| `NoUncheckedWrongDelete` | Trayscale never deletes another profile's file without first verifying the active profile. | A profile's waiting file is silently lost without being saved. |
| `AutoSaveCompletes` | Once settled with auto-save enabled and no failing save for the current profile, waiting files are saved and deleted from Taildrop. | Incoming files sit unsaved in Taildrop forever even though auto-save is on. |
| `FailureScopedToProfile` | A failed auto-save in one profile does not suppress auto-saving a same-named file in another profile. | One account's failed save silently blocks another account's incoming files with the same filename. |
| `FailedSaveNotRetried` | After a non-`ErrProfileChanged` failure in a profile, subsequent polls do not spin-retry that file until the file leaves or settings change. | A broken path or disk error causes an endless save/error loop on every poll. |
| `PendingRetried` | A deferred delete in `pendingDeletes` is executed once that profile becomes active again and reports the file. | Already-saved files remain in Taildrop forever after returning to the original account. |
| `PendingPrunedOnProfileDelete` | Deleting a profile removes its entries from `pendingDeletes`. | Stale pending-delete records accumulate for removed accounts. |
| `PendingDeletesOnlySaved` | `pendingDeletes` only deletes the exact file instance that was saved, never a newly re-sent file with different content. | A re-sent file with the same name and byte size is deleted before it is ever saved. |
| `DirMissingSavesNothing` | While the auto-save directory is unavailable (`DirOK` fails), no auto-save worker starts. | Auto-save churns and fails repeatedly while an unmounted or removed folder is missing. |
| `DirBadLoggedOnce` | A missing directory is logged once per bad path until the path becomes healthy or changes. | Logs flood on every Taildrop poll while a removable drive is disconnected. |
| `PrefsNeverHalfConfigured` | The Preferences `Auto-save` switch is never left enabled with an empty folder path after the folder chooser closes. | Auto-save appears on in Preferences while silently doing nothing. |

## Read the result

- `PASS` lists properties that held in every reachable state for that run.
- `FAIL <property>` means a new break. Open the `.out` file it names to inspect the shortest counterexample trace.
- `KNOWN FINDING still present` is expected for the findings listed below. Each known finding also runs a control check confirming it passes with the corresponding fix constant enabled.
- `FIXED? <property>` means a known finding now passes; confirm the fix with a Go test, then remove it from `KNOWN_FINDINGS` and Findings below.
- `TOOL ERROR` means TLC did not finish; read the `.out` file.

Read every result with the `/statechart` skill to turn a violation into its shortest path in plain words or inspect the reachable state graph.

## Real bug or modeling error

The script prints `code facts` first, extracted by regexes in `scripts/check-autosave`:

| Constant | TRUE when the code has | Property that fails without it |
|---|---|---|
| `OpenChecksProfile` | `Files.Open` checks `checkProfile` before and after `getWaitingFile`, and `saveFile` uses `a.files.Open` | `NoWrongSave` |
| `DeleteChecksProfile` | `Files.Delete` checks `checkProfile` before `deleteWaitingFile` | `NoUncheckedWrongDelete` |
| `SaveDefersDelete` | `deleteSaved` queues `a.pending.add(profile, file, digest)` on `ErrProfileChanged` | `PendingRetried` |
| `RetriesPending` | `App.update` `FileStatus` calls `a.retryPendingDeletes(status)` before `a.maybeAutoSaveFiles()` | `PendingRetried` |
| `PrunesDeletedProfiles` | `App.update` `ProfileStatus` calls `a.pending.prune(status.Profiles)` | `PendingPrunedOnProfileDelete` |
| `FailedKeyHasProfile` | `autoSaveState.failed` is typed `map[profileFile]struct{}` | `FailureScopedToProfile`, `AutoSaveCompletes` |
| `SavingKeyHasProfile` | `autoSaveState.inFlight` is typed `map[profileFile]struct{}` | `AutoSaveCompletes`, `PendingRetried` |
| `FailedStoredOnFail` | `autoSaveState.finish` stores into `failed` on non-`ErrProfileChanged` error | `FailedSaveNotRetried` |
| `FailedPrunedWhenGone` | `autoSaveState.pruneAndSkip` deletes vanished filenames for the active profile from `failed` | `AutoSaveCompletes` |
| `DirCheckedBeforeSave` | `maybeAutoSaveFiles` calls `autosave.DirOK(dir)` before starting workers | `DirMissingSavesNothing` |
| `DirBadDeduped` | `maybeAutoSaveFiles` logs once per bad path via `autoSaveState.markDirBad` | `DirBadLoggedOnce` |
| `SettingsClearFailures` | `settings.go` clears failures via `clearAutoSaveFailures` and calls `maybeAutoSaveFiles()` on auto-save setting change | `AutoSaveCompletes` |
| `FailureGuardsStaleGen` | `autoSaveState.clearFailures` increments `gen`, and `finish` returns `retry=true` when `attempt.gen != gen` instead of recording a failure | `AutoSaveCompletes` |
| `PrefsCancelRevertsAuto` | `settings.go` reverts `taildrop-auto-save` to `false` when folder chooser is cancelled | `PrefsNeverHalfConfigured` |
| `PendingMatchBySizeOnly` | `FALSE` when `saveFile` records the SHA-256 `fileDigest` of the saved stream, `pendingDeletes` enforces valid digests, and `retryPendingDeletes` verifies `waitingFileMatches` before deleting | `PendingDeletesOnlySaved` |

## Where the model comes from

| Model action | Code |
|---|---|
| `FilesPoll`, `MainDeliverFiles` | `internal/tsutil/files.go` pushing `FileStatus` and `App.update` (`internal/ui/app.go:160-185`) calling `retryPendingDeletes` then `maybeAutoSaveFiles` (`internal/ui/io.go:100-245`) |
| `WorkerOpen`, `WorkerCopyAndDelete`, `WorkerFinish` | `App.saveFile`, `App.deleteSaved`, `maybeAutoSaveFiles` goroutines (`internal/ui/io.go:10-245`) and `Files.Open`/`Files.Delete` (`internal/tsutil/files.go:79-119`) |
| `SwitchProfile` | Profile change on tailscaled resetting `Files` poll baseline |
| `ChangeSettings`, `MainClearFailures` | `taildrop-auto-save` / `taildrop-auto-save-dir` GSettings handlers (`internal/ui/settings.go:46-52`) |
| `DirFlap` | Filesystem availability changes checked by `autosave.DirOK` (`internal/autosave/autosave.go`) |
| `ResendSameSize` | A peer sending a new file with the same name and byte size after an outside delete |
| `DeleteOtherProfile` | `ProfileStatus` calling `a.pending.prune` (`internal/ui/app.go:190`, `internal/ui/pending.go:108-120`) |
| `PrefsToggleAuto`, `PrefsPickFolder`, `PrefsCancelFolder` | Preferences `Auto-save` switch and folder chooser callback (`internal/ui/settings.go:165-195`) |

## Bounds and assumptions

- Two profiles (`pA`, `pB`), one filename (`"x"`) so same-name cross-profile collisions are always exercised.
- Four small runs (`core`, `dir`, `resend`, `prefs`) keep TLC under ~20 seconds while covering profile switches, failures, settings races, directory flapping, same-size resends, and preferences cancellation.
- `DeleteOtherProfile` runs once queued `pending.add` callbacks have drained to isolate `pending.prune` (a late `IdleAdd` `pending.add` arriving after `ProfileStatus` has already pruned a deleted profile can still re-add an entry until the next `ProfileStatus`).
- Filesystem uniqueness (`autosave.UniquePath`) is modeled as always succeeding when `dirOK` is true and failing when a failure budget step fires.

## Findings

None on the current branch. Previously, `PendingDeletesOnlySaved` failed when a deferred pending delete matched only `{Name, Size}`. `saveFile` now records the saved file's SHA-256 digest in `pending-deletes.json`, and `retryPendingDeletes` verifies the waiting file's digest with `waitingFileMatches` before calling `deleteSaved` (re-triggering auto-save if the waiting file changed).

## Coverage

Sync commit: `5f34a54`

- `internal/ui/io.go`: `saveFile`, `deleteSaved`, `retryPendingDeletes`, `autoSaveSettings`, `clearAutoSaveFailures`, `maybeAutoSaveFiles`
- `internal/ui/pending.go`: `pendingDeletes` (`add`, `take`, `prune`)
- `internal/ui/app.go`: `App.update` (`FileStatus` and `ProfileStatus` cases)
- `internal/ui/settings.go`: `taildrop-auto-save`, `taildrop-auto-save-dir`, Preferences folder chooser cancel rollback
- `internal/tsutil/files.go`: `Files.Open`, `Files.Delete`
- `internal/autosave/autosave.go`: `Enabled`, `DirOK`
