# Shared TLC runner for ProfilesAndFiles.tla, the model of Bus, Profiles,
# Files, the switch hold, and the main thread that four skills check:
# verify-profiles, verify-files-poller, verify-switch-hold, and
# verify-autosave. Each property belongs to exactly one of them (OWNER
# below), and a skill's check script sets SKILL, sources this file, and
# calls pf_main. The model's guard constants are read from the code, so
# removing a guard in the code turns its constant FALSE and the check
# shows what breaks.
#
# The main run of each configuration checks every property of every
# skill that holds in it, so its configuration is the same whichever
# skill runs it. Its result is cached by the sha256 of the model and the
# configuration, so running all four skills explores each configuration
# once. Delete .agents/fv/profiles-and-files/out to drop the cache.
# shellcheck shell=bash

TLA_VERSION=1.7.4
TLA_SHA256=936a262061c914694dfd669a543be24573c45d5aa0ff20a8b96b23d01e050e88

# The tailscale.com version whose daemon behavior the model describes.
MODELED_TAILSCALE=v1.106.0

# RUN:PART:MaxSwitches:MaxReceives:MaxOutsideDeletes:MaxListChanges:MaxLooks:MaxDeletes:MaxSaves:MaxToggles:Resends:AutoSaveEnabled
RUNS=(
  profiles:profiles:1:0:0:1:2:0:0:0:FALSE:FALSE
  files:files:0:2:1:0:0:1:0:1:TRUE:FALSE
  switches:files:1:1:0:0:0:1:0:1:TRUE:FALSE
  autosave:files:1:0:0:0:0:0:1:0:FALSE:TRUE
  returns:files:2:0:0:0:0:0:1:0:FALSE:FALSE
)

# Which skill each property belongs to.
declare -A OWNER=(
  [ProfilesSettle]=verify-profiles
  [FailedTraySwitchNotifies]=verify-profiles
  [SwitchOffMainThread]=verify-profiles
  [FilesSettle]=verify-files-poller
  [FilesWatched]=verify-files-poller
  [NoStrayFileNotice]=verify-files-poller
  [NoDuplicateFileNotice]=verify-files-poller
  [NoMissedFileNotice]=verify-files-poller
  [NoFilesWhileOffline]=verify-files-poller
  [SwitchStaysConnected]=verify-switch-hold
  [HoldEnds]=verify-switch-hold
  [HeldStateDisabled]=verify-switch-hold
  [NoStaleFilesShown]=verify-switch-hold
  [NoStaleFilesAfterHold]=verify-switch-hold
  [NoStaleRowsWithoutList]=verify-switch-hold
  [NoWrongDelete]=verify-autosave
  [NoUncheckedWrongDelete]=verify-autosave
  [NoWrongSave]=verify-autosave
  [SavedFilesCleared]=verify-autosave
  [FileOpsOffMainThread]=verify-autosave
)

# The properties checked in each part. User switches only happen in the
# profiles part and file operations only in the files part, so
# SwitchOffMainThread and FileOpsOffMainThread are only checked where
# they can fail.
SWITCH_PROPERTIES=(SwitchStaysConnected HoldEnds HeldStateDisabled)
PROFILE_PROPERTIES=(ProfilesSettle FailedTraySwitchNotifies SwitchOffMainThread "${SWITCH_PROPERTIES[@]}")
FILE_PROPERTIES=(FilesSettle FilesWatched NoStrayFileNotice NoDuplicateFileNotice NoMissedFileNotice NoFilesWhileOffline NoWrongDelete NoUncheckedWrongDelete NoWrongSave SavedFilesCleared NoStaleFilesShown NoStaleFilesAfterHold NoStaleRowsWithoutList FileOpsOffMainThread "${SWITCH_PROPERTIES[@]}")

# Properties the current code is known to break, as PROPERTY@RUN:OVERRIDES.
# The property must hold in RUN with the comma-separated CONSTANT=VALUE
# overrides and is expected to fail without them. Entries with the same RUN
# and OVERRIDES share one TLC run. Remove an entry once the code is fixed
# and the check passes it, and remove its finding from the owner's SKILL.md.
KNOWN_FINDINGS=(
  NoWrongDelete@switches:MaxSwitches=0
  NoStaleFilesShown@switches:MaxSwitches=0
  NoMissedFileNotice@files:Resends=FALSE,MaxToggles=2
  NoMissedFileNotice@switches:Resends=FALSE
  NoStaleFilesAfterHold@switches:MaxSwitches=0
  NoWrongDelete@autosave:MaxSwitches=0
  NoStaleFilesShown@autosave:MaxSwitches=0
  NoStaleFilesAfterHold@autosave:MaxSwitches=0
  NoWrongDelete@returns:MaxSwitches=0
  NoWrongSave@returns:MaxSwitches=1
  NoStrayFileNotice@returns:MaxSwitches=1
  NoStaleFilesShown@returns:MaxSwitches=0
  NoStaleFilesAfterHold@returns:MaxSwitches=0
  SavedFilesCleared@returns:MaxSwitches=1
  NoFilesWhileOffline@files:MaxToggles=0
  NoFilesWhileOffline@switches:MaxSwitches=0,MaxToggles=0
  NoFilesWhileOffline@autosave:MaxSwitches=0
  NoFilesWhileOffline@returns:MaxSwitches=0
)

PF_ONLY= PF_RUN=
while (( $# > 0 )); do
  case $1 in
    --only) PF_ONLY=${2:?usage: check [--only PROPERTY] [--run RUN]}; shift 2 ;;
    --run) PF_RUN=${2:?usage: check [--only PROPERTY] [--run RUN]}; shift 2 ;;
    *) echo "usage: check [--only PROPERTY] [--run RUN]" >&2; exit 2 ;;
  esac
done

ROOT=$(git rev-parse --show-toplevel)
SKILL_DIR="$ROOT/.agents/skills/$SKILL"
LIB_DIR="$ROOT/.agents/fv/profiles-and-files"
OUT="$SKILL_DIR/out"
CACHE="$LIB_DIR/out/cache"
WORKERS=${TLC_WORKERS:-auto}

die() { echo "error: $*" >&2; exit 2; }

[[ -n ${PF_ONLY} && ${OWNER[$PF_ONLY]:-} != "$SKILL" ]] && die "$PF_ONLY is not a property of $SKILL"

command -v java >/dev/null || die "java not found. Install a JDK 11 or newer (for example: mise exec java@temurin-21 -- $0)."
command -v perl >/dev/null || die "perl not found."

JAR=${TLA2TOOLS_JAR:-"${XDG_CACHE_HOME:-$HOME/.cache}/trayscale/tla2tools-$TLA_VERSION.jar"}
if [[ ! -f "$JAR" ]]; then
  mkdir -p "$(dirname "$JAR")"
  echo "downloading tla2tools.jar $TLA_VERSION to $JAR"
  curl -fsSL -o "$JAR.part" "https://github.com/tlaplus/tlaplus/releases/download/v$TLA_VERSION/tla2tools.jar"
  mv "$JAR.part" "$JAR"
fi
if command -v sha256sum >/dev/null; then
  sum=$(sha256sum "$JAR" | cut -d' ' -f1)
else
  sum=$(shasum -a 256 "$JAR" | cut -d' ' -f1)
fi
[[ "$sum" == "$TLA_SHA256" ]] || die "$JAR has sha256 $sum, expected $TLA_SHA256. Delete it and rerun."

ts=$(sed -n 's/^[[:space:]]*tailscale\.com \(v[^[:space:]]*\).*/\1/p' "$ROOT/go.mod" | head -n1)
if [[ $ts != "$MODELED_TAILSCALE" ]]; then
  echo "warning: go.mod has tailscale.com $ts, but the model describes $MODELED_TAILSCALE. Recheck the ll: and td: actions in the model against $ts, then update MODELED_TAILSCALE."
fi

# anchor FILE REGEX: TRUE when REGEX (Perl, /s) matches FILE.
anchor() {
  [[ -f "$ROOT/$1" ]] && perl -0777 -ne "exit(/$2/s ? 0 : 1)" "$ROOT/$1" && echo TRUE || echo FALSE
}
all() { local v; for v in "$@"; do [[ $v == TRUE ]] || { echo FALSE; return; }; done; echo TRUE; }

# One regex per model constant. A FALSE means the guard is gone from the code,
# or the code moved and the regex needs updating. SKILL.md says how to tell.
SRC=internal/tsutil/sources.go
FILES=internal/tsutil/files.go
BUS=internal/tsutil/bus.go
APP=internal/ui/app.go
WIN=internal/ui/mainwindow.go
SELF=internal/ui/selfpage.go
HOLD=internal/ui/switchhold.go
FUNC_BODY='(?:(?!\n\}\n).)*?'
TRAY_SWITCH='OnProfileSwitch: func\(id ipn\.ProfileID\) \{(?:(?!\n\t\t\},\n).)*?'
DROPDOWN='ConnectNotify\(win\.ProfileDropDown, "selected-item", func\(\) \{(?:(?!\n\t\}\)\n).)*?'
FLAG_NAMES=()
flag() { FLAG_NAMES+=("$1"); printf -v "FLAG_$1" %s "$2"; }
flag ProfilesOnState "$(anchor $SRC 'const profilesTriggers = [^\n]*\bchangeState\b')"
FILES_RUN='func \(r \*filesRun\) run\(ctx context\.Context\) error \{'"$FUNC_BODY"
flag FilesResetOnState "$(anchor $FILES 'const filesResets = [^\n]*\bchangeState\b')"
flag ResetOnPublished "$(anchor $FILES 'reset := c&filesResets != 0 \|\| state != r\.state')"
flag FilesGatedOnline "$(all \
  "$(anchor $FILES 'func \(r \*filesRun\) run\(ctx context\.Context\) error \{\s*for \{\s*if !r\.online\(\) \{\s*r\.reset\(\)')" \
  "$(anchor $FILES 'func \(r \*filesRun\) online\(\) bool \{\s*latest := r\.f\.Bus\.latest\.Load\(\)\s*return latest != nil && latest\.Online\(\)')")"
flag DiscardStaleFetch "$(anchor $FILES "$FILES_RUN"'case filesReset:\s*continue\s*\}(?:\s*\/\/[^\n]*)*\s*if r\.drain\(\) \{\s*continue')"
flag PollWhileWaiting "$(anchor $FILES "$FILES_RUN"'r\.push\(res\.profile, res\.files\)\s*if len\(r\.last\) == 0 \{\s*continue\s*\}\s*timer = time\.After\(r\.interval\)')"
PUSH='func \(r \*filesRun\) push\(profile ipn\.ProfileID, files \[\]apitype\.WaitingFile\) \{'"$FUNC_BODY"
flag BaselineQuiet "$(anchor $FILES 'func \(r \*filesRun\) push\(profile ipn\.ProfileID, files \[\]apitype\.WaitingFile\) \{\s*if !r\.baseline \{\s*var arrived \[\]string\s*if prev, ok := r\.seen\[profile\]; ok \{\s*arrived = arrivedFiles\(prev, files\)\s*\}\s*r\.f\.New\(&FileStatus\{Profile: profile, Files: files, Arrived: arrived\}\)')"
flag SeenAcrossReset "$(all \
  "$(anchor $FILES "$PUSH"'arrived = arrivedFiles\(prev, files\)'"$FUNC_BODY"'r\.remember\(profile, files\)\s*return'"$FUNC_BODY"'r\.remember\(profile, files\)\n\}')" \
  "$(anchor $FILES 'func \(r \*filesRun\) remember\(profile ipn\.ProfileID, files \[\]apitype\.WaitingFile\) \{\s*if profile != "" \{\s*r\.seen\[profile\] = files')" \
  "$(anchor $FILES 'func \(r \*filesRun\) reset\(\) \{(?:(?!\n\}\n)(?!seen).)*?\n\}\n')")"
flag ProfileTagged "$(all \
  "$(anchor $FILES 'profile, files, err := profileWaitingFiles\(checkCtx, wait\)')" \
  "$(anchor $FILES 'func profileWaitingFiles\('"$FUNC_BODY"'before, err := currentProfile\(ctx\)'"$FUNC_BODY"'files, err := waitingFiles\(ctx, wait\)'"$FUNC_BODY"'after, err := currentProfile\(ctx\)'"$FUNC_BODY"'if after != before \{\s*return "", nil, ErrProfileChanged')" \
  "$(anchor $FILES "$FILES_RUN"'case errors\.Is\(res\.err, ErrProfileChanged\):(?:\s*\/\/[^\n]*)*\s*r\.reset\(\)\s*continue')")"
flag ResetOnProfile "$(anchor $FILES "$FILES_RUN"'if r\.baseline && res\.profile != r\.profile \{(?:\s*\/\/[^\n]*)*\s*r\.reset\(\)\s*\}\s*r\.push\(res\.profile, res\.files\)')"
CHECK_PROFILE="$(anchor $FILES 'func checkProfile\(ctx context\.Context, profile ipn\.ProfileID\) error \{\s*cur, err := currentProfile\(ctx\)\s*if err != nil \{\s*return err\s*\}\s*if cur != profile \{\s*return ErrProfileChanged')"
flag OpenChecksProfile "$(all "$CHECK_PROFILE" \
  "$(anchor $FILES 'func \(f \*Files\) Open\(ctx context\.Context, profile ipn\.ProfileID, name string\) \(io\.ReadCloser, int64, error\) \{\s*if err := checkProfile\(ctx, profile\); err != nil \{\s*return nil, 0, err\s*\}\s*r, size, err := getWaitingFile\(ctx, name\)\s*if err != nil \{\s*return nil, 0, err\s*\}\s*if err := checkProfile\(ctx, profile\); err != nil \{')" \
  "$(anchor internal/ui/io.go 'r, size, err := a\.files\.Open\(ctx, profile, file\.Name\)')")"
flag DeleteChecksProfile "$(all "$CHECK_PROFILE" \
  "$(anchor $FILES 'func \(f \*Files\) Delete\(ctx context\.Context, profile ipn\.ProfileID, name string\) error \{\s*defer f\.Refresh\(\)\s*if err := checkProfile\(ctx, profile\); err != nil \{\s*return err\s*\}\s*return deleteWaitingFile\(ctx, name\)')")"
flag DeleteDropsFile "$(anchor $FILES 'return deleteWaitingFile\(ctx, name\)')"
flag SaveDefersDelete "$(all \
  "$(anchor internal/ui/io.go 'func \(a \*App\) deleteSaved\('"$FUNC_BODY"'err := a\.files\.Delete\(ctx, profile, file\.Name\)\s*if errors\.Is\(err, tsutil\.ErrProfileChanged\) \{\s*gutil\.IdleAdd\(func\(\) \{ a\.pending\.add\(profile, file\) \}\)')" \
  "$(anchor internal/ui/io.go 'func \(a \*App\) saveFile\('"$FUNC_BODY"'err = a\.deleteSaved\(ctx, profile, file\)')")"
flag RetriesPending "$(all \
  "$(anchor $APP 'case \*tsutil\.FileStatus:(?:(?!\n\tcase ).)*?a\.waiting = status\s*a\.retryPendingDeletes\(status\)\s*a\.maybeAutoSaveFiles\(\)')" \
  "$(anchor internal/ui/io.go 'func \(a \*App\) retryPendingDeletes\('"$FUNC_BODY"'for _, file := range a\.pending\.take\(status\.Profile, status\.Files\) \{'"$FUNC_BODY"'a\.deleteSaved\(ctx, status\.Profile, file\)')")"
flag RefreshRepeats "$(anchor $FILES 'case filesRefresh:(?:\s*\/\/[^\n]*)*\s*again = again \|\| wait == 0')"
flag RefreshBuffered "$(all \
  "$(anchor $FILES 'f\.refresh = make\(chan struct\{\}, 1\)')" \
  "$(anchor $SRC 'p\.refresh = make\(chan struct\{\}, 1\)')" \
  "$(anchor $SRC 'func kick\(c chan<- struct\{\}\) \{\s*select \{\s*case c <- struct\{\}\{\}:\s*default:\s*\}')")"
flag SwitchRefreshes "$(anchor $SRC 'func \(p \*Profiles\) Switch\(ctx context\.Context, id ipn\.ProfileID\) error \{\s*defer p\.Refresh\(\)')"
flag DeleteRefreshes "$(anchor $FILES 'func \(f \*Files\) Delete\(ctx context\.Context, profile ipn\.ProfileID, name string\) error \{\s*defer f\.Refresh\(\)')"
flag WindowOpenRefreshes "$(anchor $APP 'func \(a \*App\) onAppActivate\('"$FUNC_BODY"'\ta\.files\.Refresh\(\)\s*a\.profiles\.Refresh\(\)')"
flag DropDownRefreshes "$(anchor $WIN 'onDropDownPopup\(win\.ProfileDropDown, app\.profiles\.Refresh\)')"
flag FocusRefreshes "$(all \
  "$(anchor $WIN 'onWindowActive\(&win\.MainWindow\.Window, app\.profiles\.Refresh\)')" \
  "$(anchor $WIN 'func onWindowActive\(w \*gtk\.Window, f func\(\)\) \{\s*gutil\.ConnectNotify\(w, "is-active", func\(\) \{\s*if w\.IsActive\(\) \{\s*f\(\)')")"
flag TrayOpenRefreshes "$(anchor $APP 'OnAccountsOpen: func\(\) \{ a\.profiles\.Refresh\(\) \}')"
flag TraySwitchOffMain "$(anchor $APP "$TRAY_SWITCH"'go func\(\) \{(?:(?!\n\t\t\},\n).)*?a\.profiles\.Switch\(ctx, id\)')"
flag TraySwitchFailureNotifies "$(anchor $APP "$TRAY_SWITCH"'err := a\.profiles\.Switch\(ctx, id\)\s*if err != nil \{(?:(?!\n\t\t\t\t\t\}\n).)*?a\.notify\(locale\.Get\("Switch account"\)')"
flag DropDownSwitchOffMain "$(anchor $WIN "$DROPDOWN"'go func\(\) \{(?:(?!\n\t\}\)\n).)*?app\.profiles\.Switch\(')"
flag DeleteOffMain "$(anchor $SELF 'if accept \{\s*go func\(\) \{(?:(?!\n\t\t\}\)\n).)*?a\.files\.Delete\(')"
flag SelfPageFillsFiles "$(anchor $SELF 'func \(page \*SelfPage\) init\('"$FUNC_BODY"'page\.fileModel\.Set\(a\.waiting\.Files\)\s*page\.fileProf = a\.waiting\.Profile')"
flag RowsUseListProfile "$(all \
  "$(anchor $SELF 'page\.fileModel\.Set\(a\.waiting\.Files\)\s*page\.fileProf = a\.waiting\.Profile')" \
  "$(anchor $SELF 'page\.fileModel\.Set\(status\.Files\)\s*page\.fileProf = status\.Profile')")"
flag NoticesFromArrivals "$(anchor $APP 'case \*tsutil\.FileStatus:(?:(?!\n\tcase ).)*?for _, file := range status\.Files \{\s*if slices\.Contains\(status\.Arrived, file\.Name\) \{\s*body := ')"
flag HoldGatesFiles "$(anchor $APP 'case \*tsutil\.FileStatus:(?:(?!\n\tcase ).)*?if a\.win != nil && !a\.hold\.active\(\) \{\s*a\.win\.Update\(status\)')"
flag HoldReplaysFiles "$(all \
  "$(anchor $APP 'func \(a \*App\) setSwitching\(on bool\) \{'"$FUNC_BODY"'if !on \{\s*a\.syncWindow\(\)')" \
  "$(anchor $APP 'func \(a \*App\) syncWindow\(\) \{'"$FUNC_BODY"'if a\.waiting != nil \{\s*a\.win\.Update\(a\.waiting\)')")"
flag SwitchHold "$(all \
  "$(anchor $APP 'hold, start, gen := a\.hold\.offer\(a\.online, status\)\s*if hold \{')" \
  "$(anchor $HOLD 'if online && switching\(s\) \{')" \
  "$(anchor $HOLD 'func switching\(s \*tsutil\.IPNStatus\) bool \{\s*return \(s\.State == ipn\.NoState \|\| s\.State == ipn\.Starting\) && s\.Prefs\.WantRunning\(\)')")"
flag HoldDisables "$(all \
  "$(anchor $APP 'if start \{\s*a\.setSwitching\(true\)')" \
  "$(anchor $APP 'func \(a \*App\) setSwitching\(on bool\) \{\s*a\.tray\.SetSwitching\(on\)\s*if a\.win != nil \{\s*a\.win\.SetSwitching\(on\)')" \
  "$(anchor $APP 'func \(a \*App\) onAppActivate\('"$FUNC_BODY"'a\.win\.SetSwitching\(a\.hold\.active\(\)\)')" \
  "$(anchor $APP 'func \(a \*App\) setSwitching\(on bool\) \{'"$FUNC_BODY"'a\.syncActions\(\)\n\}')" \
  "$(anchor $APP 'func \(a \*App\) syncActions\(\) \{\s*usable := a\.online && !a\.hold\.active\(\)')")"
flag HoldReenables "$(all \
  "$(anchor $APP 'a\.showIPN\(status\)\s*if wasHeld \{\s*a\.setSwitching\(false\)')" \
  "$(anchor $APP 'if s := a\.hold\.expire\(gen\); s != nil \{\s*a\.showIPN\(s\)\s*a\.setSwitching\(false\)')")"
flag HoldFallback "$(anchor $APP 'if start \{\s*a\.setSwitching\(true\)\s*gutil\.TimeoutAdd\(switchTimeout, ')"
IO=internal/ui/io.go
flag SaveOffMain "$(anchor $SELF 'go func\(\) \{\s*err := a\.saveFile\(context\.TODO\(\), profile, file, f\)')"
flag AutoSaveOffMain "$(anchor $IO 'go func\(name, dest string\) \{(?:(?!\n\t\}\)\n).)*?err := a\.saveFile\(context\.Background\(\), profile, waiting\[name\], f\)')"
flag SyncShowsEmptyWaiting "$(anchor $APP 'func \(a \*App\) syncWindow\(\) \{'"$FUNC_BODY"'if a\.waiting != nil \{\s*a\.win\.Update\(a\.waiting\)\s*\} else \{\s*a\.win\.Update\(&tsutil\.FileStatus')"

sha() { if command -v sha256sum >/dev/null; then sha256sum | cut -d' ' -f1; else shasum -a 256 | cut -d' ' -f1; fi; }

run_spec() { local r; for r in "${RUNS[@]}"; do [[ ${r%%:*} == "$1" ]] && { echo "$r"; return; }; done; die "unknown run $1"; }
run_props() { if [[ $(cut -d: -f2 <<<"$(run_spec "$1")") == profiles ]]; then echo "${PROFILE_PROPERTIES[@]}"; else echo "${FILE_PROPERTIES[@]}"; fi; }
owns() { [[ ${OWNER[$1]:-} == "$SKILL" ]]; }

# write_cfg FILE RUN OVERRIDES INVARIANTS...
write_cfg() {
  local file=$1 spec overrides=$3 kv k v
  spec=$(run_spec "$2"); shift 3
  local -A c
  IFS=: read -r _ c[Part] c[MaxSwitches] c[MaxReceives] c[MaxOutsideDeletes] \
    c[MaxListChanges] c[MaxLooks] c[MaxDeletes] c[MaxSaves] c[MaxToggles] c[Resends] c[AutoSaveEnabled] <<<"$spec"
  c[Part]="\"${c[Part]}\""
  for k in "${FLAG_NAMES[@]}"; do v="FLAG_$k"; c[$k]=${!v}; done
  IFS=, read -ra kvs <<<"$overrides"
  for kv in "${kvs[@]}"; do [[ -n $kv ]] && c[${kv%%=*}]=${kv#*=}; done
  {
    echo "SPECIFICATION Spec"
    echo "CONSTANTS"
    for k in Part MaxSwitches MaxReceives MaxOutsideDeletes MaxListChanges MaxLooks MaxDeletes MaxSaves MaxToggles Resends AutoSaveEnabled "${FLAG_NAMES[@]}"; do
      echo "  $k = ${c[$k]}"
    done
    echo "CHECK_DEADLOCK FALSE"
    echo "INVARIANT TypeOK $*"
  } >"$file"
}

# run NAME RUN OVERRIDES INVARIANTS...: prints the violated invariant,
# "none", or "tool-error". The result and TLC's output are cached by the
# model and configuration; out/NAME.out is a copy of the output.
run() {
  local name=$1 cfg key dir v
  shift
  cfg=$(mktemp)
  write_cfg "$cfg" "$@"
  key=$( (cat "$LIB_DIR/ProfilesAndFiles.tla" "$cfg"; echo "$TLA_VERSION") | sha)
  dir="$CACHE/$key"
  if [[ ! -f $dir/result ]]; then
    rm -rf "$dir" && mkdir -p "$dir"
    cp "$LIB_DIR/ProfilesAndFiles.tla" "$dir/"
    cp "$cfg" "$dir/run.cfg"
    (cd "$dir" && java -XX:+UseParallelGC -cp "$JAR" tlc2.TLC -config run.cfg \
      -workers "$WORKERS" -metadir "$dir/meta" -nowarning ProfilesAndFiles.tla) >"$dir/run.out" 2>&1 || true
    rm -rf "$dir/meta"
    if grep -q '^Model checking completed. No error has been found.' "$dir/run.out"; then
      echo none >"$dir/result"
    elif v=$(grep -oE '^Error: Invariant [A-Za-z]+ is violated' "$dir/run.out" | awk '{print $3}'); [[ -n $v ]]; then
      echo "$v" >"$dir/result"
    else
      cp "$dir/run.out" "$OUT/$name.out"
      cp "$cfg" "$OUT/$name.cfg"
      rm -rf "$dir" "$cfg"
      echo tool-error
      return
    fi
  fi
  cp "$dir/run.out" "$OUT/$name.out"
  cp "$cfg" "$OUT/$name.cfg"
  rm -f "$cfg"
  cat "$dir/result"
}

is_known() { local x; for x in "${KNOWN_FINDINGS[@]}"; do [[ ${x%%:*} == "$1@$2" ]] && return 0; done; return 1; }

pf_main() {
  echo "code facts (model constants):"
  local k v
  for k in "${FLAG_NAMES[@]}"; do
    v="FLAG_$k"; printf '  %-26s %s\n' "$k" "${!v}"
  done

  rm -rf "$OUT" && mkdir -p "$OUT"
  local known=()
  [[ -z $PF_ONLY ]] && known=("${KNOWN_FINDINGS[@]}")

  local status=0 start=$SECONDS spec name p all own result
  for spec in "${RUNS[@]}"; do
    name=${spec%%:*}
    [[ -n $PF_RUN && $name != "$PF_RUN" ]] && continue
    all=() own=()
    for p in $(run_props "$name"); do
      if [[ -n $PF_ONLY ]]; then
        [[ $p == "$PF_ONLY" ]] && all+=("$p") && own+=("$p")
        continue
      fi
      is_known "$p" "$name" && continue
      all+=("$p")
      owns "$p" && own+=("$p")
    done
    (( ${#own[@]} > 0 )) || continue
    # Every skill's properties first, so the configuration is shared.
    result=$(run "$name" "$name" "" "${all[@]}")
    if [[ $result != none && $result != tool-error ]] && ! owns "$result"; then
      result=$(run "$name" "$name" "" "${own[@]}")
    fi
    case $result in
      none) echo "PASS  ${own[*]} in $name" ;;
      tool-error) echo "TOOL ERROR, see $OUT/$name.out"; status=2 ;;
      *) echo "FAIL  $result in $name (counterexample: $OUT/$name.out)"; [[ $status == 0 ]] && status=1 ;;
    esac
  done

  local groups=() g entry r overrides props tag f
  for entry in "${known[@]}"; do
    owns "${entry%%@*}" || continue
    g=${entry#*@}
    [[ -n $PF_RUN && ${g%%:*} != "$PF_RUN" ]] && continue
    [[ " ${groups[*]} " == *" $g "* ]] || groups+=("$g")
  done
  for g in "${groups[@]}"; do
    r=${g%%:*} overrides=${g#*:}
    props=()
    for entry in "${known[@]}"; do
      [[ ${entry#*@} == "$g" ]] && owns "${entry%%@*}" && props+=("${entry%%@*}")
    done
    tag="$r-$(tr ',=' '-_' <<<"$overrides")"
    result=$(run "$tag" "$r" "$overrides" "${props[@]}")
    case $result in
      none) echo "PASS  ${props[*]} in $r with $overrides" ;;
      tool-error) echo "TOOL ERROR, see $OUT/$tag.out"; status=2 ;;
      *) echo "FAIL  $result in $r with $overrides (counterexample: $OUT/$tag.out)"; [[ $status == 0 ]] && status=1 ;;
    esac
  done
  for entry in "${known[@]}"; do
    f=${entry%%@*} r=${entry#*@}; r=${r%%:*}
    owns "$f" || continue
    [[ -n $PF_RUN && $r != "$PF_RUN" ]] && continue
    tag="$f-$r"
    result=$(run "$tag" "$r" "" "$f")
    case $result in
      "$f") echo "KNOWN FINDING still present: $f in $r (counterexample: $OUT/$tag.out)" ;;
      none) echo "FIXED? $f now passes in $r. Confirm the fix with a test, then remove it from KNOWN_FINDINGS in .agents/fv/profiles-and-files/check.sh, from Findings in MODEL.md, and from the owner's SKILL.md."; status=1 ;;
      tool-error) echo "TOOL ERROR, see $OUT/$tag.out"; status=2 ;;
      *) echo "FAIL  $result while checking $f in $r (counterexample: $OUT/$tag.out)"; [[ $status == 0 ]] && status=1 ;;
    esac
  done
  echo "model checked in $((SECONDS - start))s"

  # Coverage drift: covered code changed since the sync commit in SKILL.md.
  local sync covered drift
  sync=$(sed -n 's/^Sync commit: `\([0-9a-f]*\)`.*/\1/p' "$SKILL_DIR/SKILL.md")
  covered=$(sed -n 's/^- `\([^`]*\)`:.*/\1/p' "$SKILL_DIR/SKILL.md" | sort -u)
  if [[ -n $sync ]] && git -C "$ROOT" cat-file -e "$sync^{commit}" 2>/dev/null; then
    # shellcheck disable=SC2086
    drift=$(cd "$ROOT" && git diff --name-only "$sync" -- $covered)
    if [[ -n $drift ]]; then
      echo "covered code changed since sync commit $sync, so recheck the model against it:"
      echo "$drift" | sed 's/^/  /'
    fi
  else
    echo "warning: sync commit '$sync' from SKILL.md is not in this clone; cannot check coverage drift."
  fi

  exit $status
}
