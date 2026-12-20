------------------------------ MODULE AutoSave ------------------------------
\* Taildrop auto-save, manual save, failure memory, directory checks,
\* pending deletes across profile switches, settings changes, and the
\* Preferences auto-save folder prompt.
\*
\* Trayscale paths: io = internal/ui/io.go, pend = internal/ui/pending.go,
\* app = internal/ui/app.go, set = internal/ui/settings.go,
\* as = internal/autosave/autosave.go, files = internal/tsutil/files.go.
\*
\* Each LocalAPI call and each GTK main-thread callback (IdleAdd or dialog
\* response) is one atomic step. Background save/delete goroutines interleave
\* freely with main-thread events, profile switches, and settings changes.
\* The constants other than the bounds are code facts read from the code by
\* scripts/check-autosave. TRUE means the code has that behavior/guard.
EXTENDS Naturals, Sequences, FiniteSets

CONSTANTS
  Part,               \* "autosave" (auto-save + failures + dir + settings + pending) or "prefs" (Preferences dialog)
  MaxSwitches,        \* profile switches by user or other client
  MaxFailures,        \* read/write failures during saveFile
  MaxSettings,        \* settings changes (enable/disable/change dir)
  MaxDirFlaps,        \* auto-save dir becoming unavailable/available
  MaxResends,         \* file taken & resent with same name and size
  MaxPrunes,          \* profile deleted while pending deletes exist
  \* Code facts read from the Go source:
  OpenChecksProfile,       \* files:93-106 Open checks currentProfile before and after getWaitingFile
  DeleteChecksProfile,     \* files:116-122 Delete checks currentProfile before deleteWaitingFile
  SaveDefersDelete,        \* io:101-106 deleteSaved adds to a.pending on ErrProfileChanged
  RetriesPending,          \* app:175, io:113-131 FileStatus retries pending deletes for status.Profile
  PrunesDeletedProfiles,   \* app:185, pend:106-114 ProfileStatus prunes pending deletes for deleted profiles
  FailedKeyHasProfile,     \* io:222 autoSaveFailed keyed by (profile, name) rather than name only
  SavingKeyHasProfile,     \* io:208 autoSaving keyed by (profile, name) rather than name only
  FailedStoredOnFail,      \* io:221-223 saveFile failure (other than ErrProfileChanged) stored in autoSaveFailed
  FailedPrunedWhenGone,    \* io:185-190 maybeAutoSaveFiles drops failed names no longer in a.waiting.Files
  DirCheckedBeforeSave,    \* io:168-177 maybeAutoSaveFiles checks autosave.DirOK(dir) before saving
  DirBadDeduped,           \* io:171-174 missing dir logged only when a.autoSaveDirBad != dir
  SettingsClearFailures,   \* set:46-52 taildrop-auto-save(-dir) change calls clearAutoSaveFailures + maybeAutoSaveFiles
  FailureGuardsStaleGen,   \* io:143,225 clearAutoSaveFailures increments autoSaveGen; stale worker retries instead of storing failed
  PrefsCancelRevertsAuto,  \* set:195-205 enabling auto-save with empty dir opens folder picker; cancel sets false
  PendingMatchBySizeOnly   \* pend:86-97 pendingDeletes.take matches apitype.WaitingFile (name+size), not arrival ID

Profiles == {"A", "B"}
Dirs == {"", "D1", "D2"}
NoFile == [present |-> FALSE, gen |-> 0]

VARIABLES
  \* Daemon / tailnet state
  curProf,        \* current active profile in tailscaled ("A" or "B")
  aliveProfs,     \* subset of Profiles that still exist in tailscaled
  dFiles,         \* [Profiles -> [present: BOOLEAN, gen: Nat]] waiting file "x" per profile
  nextGen,        \* monotonic arrival ID (ghost: distinguishes resent same-name/size files)

  \* Settings & filesystem state
  settingOn,      \* GSetting taildrop-auto-save
  settingDir,     \* GSetting taildrop-auto-save-dir ("" | "D1" | "D2")
  dirOK,          \* [ {"D1", "D2"} -> BOOLEAN ] whether dir exists and is a directory
  prefsPicker,    \* "idle" | "picking_on_enable" | "picking_change" (set:162-205)

  \* App main-thread state
  waiting,        \* [ok: BOOLEAN, prof: Profiles, present: BOOLEAN, gen: Nat] (App.waiting, app:58)
  lastPushed,     \* [ok: BOOLEAN, prof: Profiles, present: BOOLEAN] mirrors Files.run's last pushed list
  pending,        \* set of [prof: Profiles, gen: Nat] (gen is ghost; code matches only prof + name/size)
  autoSaveGen,    \* Nat: incremented by clearAutoSaveFailures (app:62, io:142)
  autoSaveDirBad, \* "" | "D1" | "D2" (app:63)
  dirBadLogs,     \* Nat: count of unavailable-dir error logs
  dirBadLogAtDir, \* ghost: whether we already logged for current bad dir since last ok/change

  \* Concurrent maps (app:60-61)
  \* When SavingKeyHasProfile / FailedKeyHasProfile is FALSE, key is "x" (represented as "ALL");
  \* when TRUE, key is profile ("A" or "B").
  autoSaving,     \* SUBSET (Profiles \cup {"ALL"})
  autoSaveFailed, \* SUBSET (Profiles \cup {"ALL"})

  \* Main-thread IdleAdd queue: {"pending_add", prof, gen} | {"settings_changed"} | {"retry_autosave"}
  mainQ,

  \* Background workers (at most 1 per profile + 1 retry worker)
  \* pc: "idle" | "open" | "deleting" | "retry_del"
  workers,        \* [Profiles -> [pc, dir, fileProf, readProf, gen, sgen, failed]]

  \* Ghost tracking for invariants
  savedGens,      \* set of [prof: Profiles, gen: Nat] written to disk
  wrongSave,      \* TRUE if a save wrote a file from a different profile than requested
  uncheckedDel,   \* TRUE if a delete hit wrong profile without passing Files.Delete's check
  wrongPendingDel,\* TRUE if retryPendingDeletes deleted an arrival that was never saved
  badDirWrite,    \* TRUE if saveFile was started while dirOK[settingDir] was FALSE
  dupDirLog,      \* TRUE if missing dir was logged twice in a row without dir changing or recovering
  missedDirLog,   \* TRUE if a list arrived with missing dir and dirBadLogs didn't increment on first occurrence
  failedReads,    \* [Profiles -> Nat] count of failed reads per profile while same arrival stays waiting
  failedAtCurGen, \* [Profiles -> BOOLEAN] whether a save started at the current autoSaveGen failed
  budget

vars == <<
  curProf, aliveProfs, dFiles, nextGen,
  settingOn, settingDir, dirOK, prefsPicker,
  waiting, lastPushed, pending, autoSaveGen, autoSaveDirBad, dirBadLogs, dirBadLogAtDir,
  autoSaving, autoSaveFailed, mainQ, workers,
  savedGens, wrongSave, uncheckedDel, wrongPendingDel, badDirWrite,
  dupDirLog, missedDirLog, failedReads, failedAtCurGen, budget
>>

IdleWorker == [pc |-> "idle", dir |-> "", fileProf |-> "A", readProf |-> "A", gen |-> 0, sgen |-> 0, failed |-> FALSE]

SaveKey(p) == IF SavingKeyHasProfile THEN p ELSE "ALL"
FailKey(p) == IF FailedKeyHasProfile THEN p ELSE "ALL"

Enabled(on, d) == on /\ d # ""  \* as:17-19

Init ==
  /\ curProf = "A"
  /\ aliveProfs = Profiles
  /\ dFiles = [p \in Profiles |->
       IF p = "A" THEN [present |-> TRUE, gen |-> 1]
                  ELSE [present |-> TRUE, gen |-> 2]]
  /\ nextGen = 3
  /\ IF Part = "prefs"
     THEN /\ settingOn = FALSE
          /\ settingDir = ""
          /\ dirOK = [d \in {"D1", "D2"} |-> TRUE]
     ELSE /\ settingOn = TRUE
          /\ settingDir = "D1"
          /\ dirOK = [d \in {"D1", "D2"} |-> TRUE]
  /\ prefsPicker = "idle"
  /\ waiting = [ok |-> FALSE, prof |-> "A", present |-> FALSE, gen |-> 0]
  /\ lastPushed = [ok |-> FALSE, prof |-> "A", present |-> FALSE]
  /\ pending = {}
  /\ autoSaveGen = 0
  /\ autoSaveDirBad = ""
  /\ dirBadLogs = 0
  /\ dirBadLogAtDir = FALSE
  /\ autoSaving = {}
  /\ autoSaveFailed = {}
  /\ mainQ = <<>>
  /\ workers = [p \in Profiles |-> IdleWorker]
  /\ savedGens = {}
  /\ wrongSave = FALSE
  /\ uncheckedDel = FALSE
  /\ wrongPendingDel = FALSE
  /\ badDirWrite = FALSE
  /\ dupDirLog = FALSE
  /\ missedDirLog = FALSE
  /\ failedReads = [p \in Profiles |-> 0]
  /\ failedAtCurGen = [p \in Profiles |-> FALSE]
  /\ budget = [switches |-> 0, failures |-> 0, settings |-> 0,
               dirFlaps |-> 0, resends |-> 0, prunes |-> 0]

\* ---------------- maybeAutoSaveFiles (io:158-226) ----------------

\* Computes the effect of maybeAutoSaveFiles() on the main thread given
\* current waiting, settingOn, settingDir, dirOK, autoSaveGen, autoSaving, autoSaveFailed, workers.
MaybeAutoSave(w, on, d, dOK, sGen, badDir, badLogged, saving, failed, ws) ==
  IF ~w.ok \/ ~Enabled(on, d)
  THEN [badDir |-> badDir, badLogged |-> badLogged, logs |-> 0,
        dupLog |-> FALSE, missLog |-> FALSE, badWrite |-> FALSE,
        saving |-> saving, failed |-> failed, ws |-> ws]
  ELSE IF DirCheckedBeforeSave /\ ~dOK[d]
  THEN LET shouldLog == IF DirBadDeduped THEN badDir # d ELSE TRUE
           alreadyBad == badLogged /\ badDir = d
       IN [badDir |-> d, badLogged |-> TRUE,
           logs |-> IF shouldLog THEN 1 ELSE 0,
           dupLog |-> (shouldLog /\ alreadyBad),
           missLog |-> (~shouldLog /\ ~alreadyBad),
           badWrite |-> FALSE,
           saving |-> saving, failed |-> failed, ws |-> ws]
  ELSE \* Dir OK (or DirOK skipped): prune failed if not in w, then maybe launch save
       LET prunedFailed ==
             IF ~FailedPrunedWhenGone THEN failed
             ELSE IF w.present THEN failed
                  ELSE failed \ {FailKey(w.prof)}
           sk == SaveKey(w.prof)
           fk == FailKey(w.prof)
           canStart ==
             /\ w.present
             /\ sk \notin saving
             /\ fk \notin prunedFailed
             /\ ws[w.prof].pc = "idle"
       IN [badDir |-> "", badLogged |-> FALSE, logs |-> 0,
           dupLog |-> FALSE, missLog |-> FALSE,
           badWrite |-> (canStart /\ ~dOK[d]),
           saving |-> IF canStart THEN saving \cup {sk} ELSE saving,
           failed |-> prunedFailed,
           ws |-> IF canStart
                  THEN [ws EXCEPT ![w.prof] = [pc |-> "open", dir |-> d,
                          fileProf |-> w.prof, readProf |-> w.prof, gen |-> w.gen, sgen |-> sGen, failed |-> FALSE]]
                  ELSE ws]

\* ---------------- FileStatus arrives on main thread (app:160-180) ----------------

\* Files.run pushes a FileStatus for curProf whenever it differs from lastPushed
\* (files:367-384). App.update sets a.waiting, calls retryPendingDeletes, then maybeAutoSaveFiles.
PushFileStatus ==
  /\ Part = "autosave"
  /\ curProf \in aliveProfs
  /\ LET cur == dFiles[curProf]
         newW == [ok |-> TRUE, prof |-> curProf, present |-> cur.present, gen |-> cur.gen]
     IN
     /\ (~lastPushed.ok \/ lastPushed.prof # curProf \/ lastPushed.present # cur.present)
     /\ lastPushed' = [ok |-> TRUE, prof |-> curProf, present |-> cur.present]
     /\ waiting' = newW
     \* retryPendingDeletes (io:113-131): takes all entries for curProf; if matching cur.present
     \* and autoSaving[name] is free, starts retry_del; if autoSaving[name] is busy, re-adds to pending.
     /\ LET forProf == {e \in pending : e.prof = curProf}
            remPend == pending \ forProf
            matched == IF RetriesPending /\ cur.present THEN forProf ELSE {}
            sk == SaveKey(curProf)
            canRetry == matched # {} /\ sk \notin autoSaving /\ workers[curProf].pc = "idle"
            picked == IF canRetry THEN CHOOSE e \in matched : TRUE ELSE [prof |-> "A", gen |-> 0]
            pendAfterRetry ==
              IF ~RetriesPending THEN pending
              ELSE IF canRetry THEN remPend
              ELSE IF matched # {} THEN remPend \cup matched \* busy -> re-added (io:118)
              ELSE remPend \* not waiting anymore -> forgotten (pend:86-97)
            savingAfterRetry == IF canRetry THEN autoSaving \cup {sk} ELSE autoSaving
            wsAfterRetry ==
              IF canRetry
              THEN [workers EXCEPT ![curProf] = [pc |-> "retry_del", dir |-> "",
                      fileProf |-> curProf, readProf |-> curProf, gen |-> picked.gen, sgen |-> autoSaveGen, failed |-> FALSE]]
              ELSE workers
            res == MaybeAutoSave(newW, settingOn, settingDir, dirOK, autoSaveGen,
                                 autoSaveDirBad, dirBadLogAtDir,
                                 savingAfterRetry, autoSaveFailed, wsAfterRetry)
        IN
        /\ pending' = pendAfterRetry
        /\ autoSaveDirBad' = res.badDir
        /\ dirBadLogAtDir' = res.badLogged
        /\ dirBadLogs' = dirBadLogs + res.logs
        /\ dupDirLog' = (dupDirLog \/ res.dupLog)
        /\ missedDirLog' = (missedDirLog \/ res.missLog)
        /\ badDirWrite' = (badDirWrite \/ res.badWrite)
        /\ autoSaving' = res.saving
        /\ autoSaveFailed' = res.failed
        /\ workers' = res.ws
  /\ UNCHANGED <<curProf, aliveProfs, dFiles, nextGen, settingOn, settingDir,
                 dirOK, prefsPicker, autoSaveGen, mainQ, savedGens, wrongSave, uncheckedDel,
                 wrongPendingDel, failedReads, failedAtCurGen, budget>>

\* ---------------- Background saveFile steps (io:49-95, files:93-122) ----------------

\* Step 1: Files.Open(ctx, profile, "x") + write to dest (io:56-80).
\* OpenChecksProfile checks currentProfile before and after getWaitingFile.
WorkerOpenAndWrite(p) ==
  /\ Part = "autosave"
  /\ workers[p].pc = "open"
  /\ LET w == workers[p]
         sk == SaveKey(p)
         fk == FailKey(p)
         cur == dFiles[curProf]
     IN
     \/ \* Profile already changed before Open: ErrProfileChanged, not marked failed (io:221)
        /\ OpenChecksProfile
        /\ curProf # w.fileProf
        /\ workers' = [workers EXCEPT ![p] = IdleWorker]
        /\ autoSaving' = autoSaving \ {sk}
        /\ UNCHANGED <<dFiles, autoSaveFailed, mainQ, savedGens, wrongSave, failedReads, failedAtCurGen, budget>>
     \/ \* Read/write succeeds on curProf's file
        /\ (curProf = w.fileProf \/ ~OpenChecksProfile)
        /\ cur.present
        /\ savedGens' = savedGens \cup {[prof |-> curProf, gen |-> cur.gen]}
        /\ wrongSave' = (wrongSave \/ (curProf # w.fileProf))
        /\ workers' = [workers EXCEPT ![p] = [@ EXCEPT !.pc = "deleting", !.readProf = curProf, !.gen = cur.gen]]
        /\ UNCHANGED <<dFiles, autoSaving, autoSaveFailed, mainQ, failedReads, failedAtCurGen, budget>>
     \/ \* Read/write fails (non-ErrProfileChanged error): mark autoSaveFailed or retry if stale gen (io:221-235)
        /\ (curProf = w.fileProf \/ ~OpenChecksProfile)
        /\ cur.present
        /\ budget.failures < MaxFailures
        /\ budget' = [budget EXCEPT !.failures = @ + 1]
        /\ workers' = [workers EXCEPT ![p] = IdleWorker]
        /\ autoSaving' = autoSaving \ {sk}
        /\ failedReads' = [failedReads EXCEPT ![p] = @ + 1]
        /\ IF FailureGuardsStaleGen /\ w.sgen # autoSaveGen
           THEN /\ mainQ' = Append(mainQ, [kind |-> "retry_autosave"])
                /\ UNCHANGED <<autoSaveFailed, failedAtCurGen>>
           ELSE /\ autoSaveFailed' = IF FailedStoredOnFail THEN autoSaveFailed \cup {fk} ELSE autoSaveFailed
                /\ failedAtCurGen' = IF w.sgen = autoSaveGen THEN [failedAtCurGen EXCEPT ![p] = TRUE] ELSE failedAtCurGen
                /\ UNCHANGED mainQ
        /\ UNCHANGED <<dFiles, savedGens, wrongSave>>
  /\ UNCHANGED <<curProf, aliveProfs, nextGen, settingOn, settingDir, dirOK,
                 prefsPicker, waiting, lastPushed, pending, autoSaveGen, autoSaveDirBad,
                 dirBadLogs, dirBadLogAtDir, uncheckedDel, wrongPendingDel,
                 badDirWrite, dupDirLog, missedDirLog>>

\* Step 2: deleteSaved -> Files.Delete (io:82-91, io:101-107, files:116-122).
\* Also handles retry_del from retryPendingDeletes.
WorkerDelete(p) ==
  /\ Part = "autosave"
  /\ workers[p].pc \in {"deleting", "retry_del"}
  /\ LET w == workers[p]
         sk == SaveKey(p)
         isRetry == w.pc = "retry_del"
     IN
     /\ workers' = [workers EXCEPT ![p] = IdleWorker]
     /\ autoSaving' = autoSaving \ {sk}
     /\ IF DeleteChecksProfile /\ curProf # w.fileProf
        THEN \* ErrProfileChanged -> IdleAdd pending.add (io:103-105)
             /\ mainQ' = IF SaveDefersDelete
                         THEN Append(mainQ, [kind |-> "pending_add", prof |-> w.fileProf, gen |-> w.gen])
                         ELSE mainQ
             /\ UNCHANGED <<dFiles, uncheckedDel, wrongPendingDel>>
        ELSE \* Verifies SHA-256 (when ~PendingMatchBySizeOnly) then deletes curProf's file "x"
             /\ LET target == dFiles[curProf]
                    hashMismatch == isRetry /\ ~PendingMatchBySizeOnly /\ target.present /\ target.gen # w.gen
                    unsavedTarget == isRetry /\ target.present /\ ~hashMismatch /\
                                     ([prof |-> curProf, gen |-> target.gen] \notin savedGens)
                IN
                IF hashMismatch
                THEN /\ UNCHANGED <<dFiles, uncheckedDel, wrongPendingDel>>
                     /\ mainQ' = Append(mainQ, [kind |-> "retry_autosave"])
                ELSE /\ dFiles' = [dFiles EXCEPT ![curProf] = NoFile]
                     /\ uncheckedDel' = (uncheckedDel \/ (curProf # w.fileProf))
                     /\ wrongPendingDel' = (wrongPendingDel \/ unsavedTarget)
                     /\ UNCHANGED mainQ
  /\ UNCHANGED <<curProf, aliveProfs, nextGen, settingOn, settingDir, dirOK,
                 prefsPicker, waiting, lastPushed, pending, autoSaveGen, autoSaveDirBad,
                 dirBadLogs, dirBadLogAtDir, autoSaveFailed, savedGens, wrongSave,
                 badDirWrite, dupDirLog, missedDirLog, failedReads, failedAtCurGen, budget>>

\* ---------------- Main-thread IdleAdd callbacks ----------------

MainRunsIdle ==
  /\ Part = "autosave"
  /\ mainQ # <<>>
  /\ LET ev == Head(mainQ) IN
     /\ mainQ' = Tail(mainQ)
     /\ IF ev.kind = "pending_add"
        THEN /\ pending' = pending \cup {[prof |-> ev.prof, gen |-> ev.gen]}
             /\ UNCHANGED <<autoSaveGen, autoSaveDirBad, dirBadLogs, dirBadLogAtDir, dupDirLog,
                            missedDirLog, badDirWrite, autoSaving, autoSaveFailed, workers, failedAtCurGen>>
        ELSE IF ev.kind = "retry_autosave"
        THEN /\ LET res == MaybeAutoSave(waiting, settingOn, settingDir, dirOK, autoSaveGen,
                                         autoSaveDirBad, dirBadLogAtDir,
                                         autoSaving, autoSaveFailed, workers)
                IN
                /\ autoSaveDirBad' = res.badDir
                /\ dirBadLogAtDir' = res.badLogged
                /\ dirBadLogs' = dirBadLogs + res.logs
                /\ dupDirLog' = (dupDirLog \/ res.dupLog)
                /\ missedDirLog' = (missedDirLog \/ res.missLog)
                /\ badDirWrite' = (badDirWrite \/ res.badWrite)
                /\ autoSaving' = res.saving
                /\ autoSaveFailed' = res.failed
                /\ workers' = res.ws
                /\ UNCHANGED <<pending, autoSaveGen, failedAtCurGen>>
        ELSE \* "settings_changed" (set:46-52): clearAutoSaveFailures + maybeAutoSaveFiles
             /\ LET nextSGen == IF SettingsClearFailures /\ FailureGuardsStaleGen THEN autoSaveGen + 1 ELSE autoSaveGen
                    clearedFailed == IF SettingsClearFailures THEN {} ELSE autoSaveFailed
                    clearedBad == IF SettingsClearFailures THEN "" ELSE autoSaveDirBad
                    clearedBadLog == IF SettingsClearFailures THEN FALSE ELSE dirBadLogAtDir
                    res == MaybeAutoSave(waiting, settingOn, settingDir, dirOK, nextSGen,
                                         clearedBad, clearedBadLog,
                                         autoSaving, clearedFailed, workers)
                IN
                /\ autoSaveGen' = nextSGen
                /\ failedAtCurGen' = IF SettingsClearFailures THEN [p \in Profiles |-> FALSE] ELSE failedAtCurGen
                /\ autoSaveDirBad' = res.badDir
                /\ dirBadLogAtDir' = res.badLogged
                /\ dirBadLogs' = dirBadLogs + res.logs
                /\ dupDirLog' = (dupDirLog \/ res.dupLog)
                /\ missedDirLog' = (missedDirLog \/ res.missLog)
                /\ badDirWrite' = (badDirWrite \/ res.badWrite)
                /\ autoSaving' = res.saving
                /\ autoSaveFailed' = res.failed
                /\ workers' = res.ws
                /\ UNCHANGED pending
  /\ UNCHANGED <<curProf, aliveProfs, dFiles, nextGen, settingOn, settingDir,
                 dirOK, prefsPicker, waiting, lastPushed, savedGens, wrongSave,
                 uncheckedDel, wrongPendingDel, failedReads, budget>>

\* ---------------- External & user events (autosave part) ----------------

SwitchProfile ==
  /\ Part = "autosave"
  /\ budget.switches < MaxSwitches
  /\ \E p \in aliveProfs \ {curProf} :
       /\ curProf' = p
       \* Profile switch fires changeState -> filesRun.reset() (files:61,340,350).
       /\ lastPushed' = [ok |-> FALSE, prof |-> p, present |-> FALSE]
  /\ budget' = [budget EXCEPT !.switches = @ + 1]
  /\ UNCHANGED <<aliveProfs, dFiles, nextGen, settingOn, settingDir, dirOK,
                 prefsPicker, waiting, pending, autoSaveGen, autoSaveDirBad,
                 dirBadLogs, dirBadLogAtDir, autoSaving, autoSaveFailed, mainQ,
                 workers, savedGens, wrongSave, uncheckedDel, wrongPendingDel,
                 badDirWrite, dupDirLog, missedDirLog, failedReads, failedAtCurGen>>

\* A waiting file in some profile is taken externally and resent under same name & size.
ResendFile ==
  /\ Part = "autosave"
  /\ budget.resends < MaxResends
  /\ \E p \in aliveProfs :
       /\ dFiles[p].present
       /\ dFiles' = [dFiles EXCEPT ![p] = [present |-> TRUE, gen |-> nextGen]]
       /\ nextGen' = nextGen + 1
       /\ failedReads' = [failedReads EXCEPT ![p] = 0]
       /\ failedAtCurGen' = [failedAtCurGen EXCEPT ![p] = FALSE]
  /\ budget' = [budget EXCEPT !.resends = @ + 1]
  /\ UNCHANGED <<curProf, aliveProfs, settingOn, settingDir, dirOK, prefsPicker,
                 waiting, lastPushed, pending, autoSaveGen, autoSaveDirBad, dirBadLogs,
                 dirBadLogAtDir, autoSaving, autoSaveFailed, mainQ, workers,
                 savedGens, wrongSave, uncheckedDel, wrongPendingDel, badDirWrite,
                 dupDirLog, missedDirLog>>

\* Filesystem directory disappears or comes back (io:168-177).
FlapDir ==
  /\ Part = "autosave"
  /\ budget.dirFlaps < MaxDirFlaps
  /\ settingDir \in {"D1", "D2"}
  /\ dirOK' = [dirOK EXCEPT ![settingDir] = ~@]
  \* Also allow Files to deliver a new list (e.g. another arrival/poll) so maybeAutoSaveFiles runs again.
  /\ lastPushed' = [ok |-> FALSE, prof |-> curProf, present |-> FALSE]
  /\ budget' = [budget EXCEPT !.dirFlaps = @ + 1]
  /\ UNCHANGED <<curProf, aliveProfs, dFiles, nextGen, settingOn, settingDir,
                 prefsPicker, waiting, pending, autoSaveGen, autoSaveDirBad, dirBadLogs,
                 dirBadLogAtDir, autoSaving, autoSaveFailed, mainQ, workers,
                 savedGens, wrongSave, uncheckedDel, wrongPendingDel, badDirWrite,
                 dupDirLog, missedDirLog, failedReads, failedAtCurGen>>

\* User changes auto-save directory in settings (set:46-52).
ChangeAutoSaveDir ==
  /\ Part = "autosave"
  /\ budget.settings < MaxSettings
  /\ \E d \in {"D1", "D2"} \ {settingDir} :
       settingDir' = d
  /\ mainQ' = Append(mainQ, [kind |-> "settings_changed"])
  /\ budget' = [budget EXCEPT !.settings = @ + 1]
  /\ UNCHANGED <<curProf, aliveProfs, dFiles, nextGen, settingOn, dirOK,
                 prefsPicker, waiting, lastPushed, pending, autoSaveGen, autoSaveDirBad,
                 dirBadLogs, dirBadLogAtDir, autoSaving, autoSaveFailed, workers,
                 savedGens, wrongSave, uncheckedDel, wrongPendingDel, badDirWrite,
                 dupDirLog, missedDirLog, failedReads, failedAtCurGen>>

\* Non-current profile is deleted in tailscaled and ProfileStatus prunes pending (app:185, pend:106-114).
\* Only triggers once no worker is still saving/deleting for that profile (or after settle) so we test prune itself.
DeleteOtherProfile ==
  /\ Part = "autosave"
  /\ budget.prunes < MaxPrunes
  /\ mainQ = <<>>
  /\ \E p \in aliveProfs \ {curProf} :
       /\ workers[p].pc = "idle"
       /\ aliveProfs' = aliveProfs \ {p}
       /\ pending' = IF PrunesDeletedProfiles
                     THEN {e \in pending : e.prof # p}
                     ELSE pending
  /\ budget' = [budget EXCEPT !.prunes = @ + 1]
  /\ UNCHANGED <<curProf, dFiles, nextGen, settingOn, settingDir, dirOK,
                 prefsPicker, waiting, lastPushed, autoSaveGen, autoSaveDirBad, dirBadLogs,
                 dirBadLogAtDir, autoSaving, autoSaveFailed, mainQ, workers,
                 savedGens, wrongSave, uncheckedDel, wrongPendingDel, badDirWrite,
                 dupDirLog, missedDirLog, failedReads, failedAtCurGen>>

\* ---------------- Preferences auto-save toggle & folder picker (set:154-205) ----------------

\* User toggles TaildropAutoSaveRow in PreferencesDialog.
PrefsToggleAutoSave ==
  /\ Part = "prefs"
  /\ prefsPicker = "idle"
  /\ budget.settings < MaxSettings
  /\ budget' = [budget EXCEPT !.settings = @ + 1]
  /\ IF settingOn
     THEN /\ settingOn' = FALSE
          /\ prefsPicker' = "idle"
     ELSE /\ settingOn' = TRUE
          \* set:195-205: enabling with empty dir opens folder picker
          /\ prefsPicker' = IF settingDir = "" THEN "picking_on_enable" ELSE "idle"
  /\ UNCHANGED <<curProf, aliveProfs, dFiles, nextGen, settingDir, dirOK,
                 waiting, lastPushed, pending, autoSaveGen, autoSaveDirBad, dirBadLogs,
                 dirBadLogAtDir, autoSaving, autoSaveFailed, mainQ, workers,
                 savedGens, wrongSave, uncheckedDel, wrongPendingDel, badDirWrite,
                 dupDirLog, missedDirLog, failedReads, failedAtCurGen>>

\* User clicks folder button while auto-save is active (set:156-160, 189-191).
PrefsClickFolder ==
  /\ Part = "prefs"
  /\ prefsPicker = "idle"
  /\ settingOn
  /\ budget.settings < MaxSettings
  /\ budget' = [budget EXCEPT !.settings = @ + 1]
  /\ prefsPicker' = "picking_change"
  /\ UNCHANGED <<curProf, aliveProfs, dFiles, nextGen, settingOn, settingDir, dirOK,
                 waiting, lastPushed, pending, autoSaveGen, autoSaveDirBad, dirBadLogs,
                 dirBadLogAtDir, autoSaving, autoSaveFailed, mainQ, workers,
                 savedGens, wrongSave, uncheckedDel, wrongPendingDel, badDirWrite,
                 dupDirLog, missedDirLog, failedReads, failedAtCurGen>>

\* Folder picker completes with a chosen folder (set:183-185).
PrefsPickFolder ==
  /\ Part = "prefs"
  /\ prefsPicker \in {"picking_on_enable", "picking_change"}
  /\ \E d \in {"D1", "D2"} : settingDir' = d
  /\ prefsPicker' = "idle"
  /\ UNCHANGED <<curProf, aliveProfs, dFiles, nextGen, settingOn, dirOK,
                 waiting, lastPushed, pending, autoSaveGen, autoSaveDirBad, dirBadLogs,
                 dirBadLogAtDir, autoSaving, autoSaveFailed, mainQ, workers,
                 savedGens, wrongSave, uncheckedDel, wrongPendingDel, badDirWrite,
                 dupDirLog, missedDirLog, failedReads, failedAtCurGen, budget>>

\* Folder picker is cancelled/dismissed (set:174-182, 202-204).
PrefsCancelFolder ==
  /\ Part = "prefs"
  /\ prefsPicker \in {"picking_on_enable", "picking_change"}
  /\ IF prefsPicker = "picking_on_enable" /\ PrefsCancelRevertsAuto
     THEN settingOn' = FALSE
     ELSE UNCHANGED settingOn
  /\ prefsPicker' = "idle"
  /\ UNCHANGED <<curProf, aliveProfs, dFiles, nextGen, settingDir, dirOK,
                 waiting, lastPushed, pending, autoSaveGen, autoSaveDirBad, dirBadLogs,
                 dirBadLogAtDir, autoSaving, autoSaveFailed, mainQ, workers,
                 savedGens, wrongSave, uncheckedDel, wrongPendingDel, badDirWrite,
                 dupDirLog, missedDirLog, failedReads, failedAtCurGen, budget>>

Next ==
  \/ PushFileStatus
  \/ \E p \in Profiles : WorkerOpenAndWrite(p) \/ WorkerDelete(p)
  \/ MainRunsIdle
  \/ SwitchProfile
  \/ ResendFile
  \/ FlapDir
  \/ ChangeAutoSaveDir
  \/ DeleteOtherProfile
  \/ PrefsToggleAutoSave
  \/ PrefsClickFolder
  \/ PrefsPickFolder
  \/ PrefsCancelFolder

Spec == Init /\ [][Next]_vars

\* ---------------- Properties ----------------

Settled ==
  /\ mainQ = <<>>
  /\ \A p \in Profiles : workers[p].pc = "idle"
  /\ autoSaving = {}
  /\ lastPushed.ok
  /\ lastPushed.prof = curProf
  /\ lastPushed.present = dFiles[curProf].present

TypeOK ==
  /\ curProf \in Profiles
  /\ aliveProfs \subseteq Profiles
  /\ settingOn \in BOOLEAN
  /\ settingDir \in Dirs
  /\ prefsPicker \in {"idle", "picking_on_enable", "picking_change"}
  /\ autoSaveDirBad \in Dirs

\* 1. A save never reads/writes a file from a different profile than the list's profile.
NoWrongSave == ~wrongSave

\* 2. No delete hits another profile without passing Files.Delete's check.
NoUncheckedWrongDelete == ~uncheckedDel

\* 3. With auto-save enabled, a usable dir, and no failure recorded at the current
\* autoSaveGen for curProf, once settled the current profile's waiting file has
\* been saved and deleted.
AutoSaveCompletes ==
  (Part = "autosave" /\ Settled /\ Enabled(settingOn, settingDir) /\ dirOK[settingDir] /\
   ~failedAtCurGen[curProf]) =>
    ~dFiles[curProf].present

\* 4. A failed auto-save in one profile never blocks auto-saving a same-named file
\* in another profile (autoSaveFailed must be scoped per profile, not filename-only).
FailureScopedToProfile ==
  (Part = "autosave" /\ Settled /\ Enabled(settingOn, settingDir) /\ dirOK[settingDir] /\
   ~failedAtCurGen[curProf]) =>
    ~dFiles[curProf].present

\* 5. After an auto-save fails for an arrival, it is not retried while the same
\* arrival stays waiting and settings don't change (at most 1 + MaxSettings reads).
FailedSaveNotRetried ==
  \A p \in Profiles : failedReads[p] <= 1 + budget.settings

\* 6. While the auto-save directory is missing, no save is started to it.
DirMissingSavesNothing == ~badDirWrite

\* 7. A missing directory is logged once until the directory changes or recovers.
DirBadLoggedOnce == ~dupDirLog /\ ~missedDirLog

\* 8. A pending delete for curProf is deleted once curProf's list arrives and settles.
PendingRetried ==
  (Part = "autosave" /\ Settled /\ dFiles[curProf].present) =>
    \A e \in pending : e.prof # curProf

\* 9. Pending deletes for a deleted profile are pruned on ProfileStatus.
PendingPrunedOnProfileDelete ==
  \A e \in pending : e.prof \in aliveProfs

\* 10. A pending-delete retry never deletes a newly arrived file that was never saved.
PendingDeletesOnlySaved == ~wrongPendingDel

\* 11. In Preferences, once no folder picker is open, auto-save is never enabled
\* without a configured folder.
PrefsNeverHalfConfigured ==
  (Part = "prefs" /\ prefsPicker = "idle") => (settingOn => settingDir # "")
=============================================================================
