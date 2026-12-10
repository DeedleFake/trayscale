#!/usr/bin/env bash
# Model-checks .agents/fv/connection/Connection.tla with TLC for one
# skill, checking only the properties that skill owns. The model's guard
# constants are read from the code, so removing a guard in the code turns
# its constant FALSE and the check shows what breaks. MODEL.md describes
# the model.
#
# usage: SKILL=verify-connection|verify-bus check.sh [--only PROPERTY]
set -euo pipefail

# The latest stable tla2tools.jar release. Upstream's v1.8.0 and rolling tags
# are prereleases whose jar is replaced on each build, so a checksum of either
# goes stale.
TLA_VERSION=1.7.4
TLA_SHA256=936a262061c914694dfd669a543be24573c45d5aa0ff20a8b96b23d01e050e88

# The tailscale.com version whose daemon behavior the model describes.
MODELED_TAILSCALE=v1.106.0

# Properties the current code is known to break, as PROPERTY:OVERRIDES.
# The property must hold with the comma-separated CONSTANT=VALUE overrides
# (the control) and is expected to fail without them. --only PROPERTY on a
# known finding checks it with its overrides. Remove an entry once the
# code is fixed and the check passes it.
KNOWN_FINDINGS=()

# The properties each skill owns: verify-connection the App's connection
# and login lifecycle, verify-bus the Bus's hold and reconnect.
case ${SKILL:-} in
  verify-connection) PROPERTIES=(OfflineIdleAndCleared NeedsAuthPromptsLogin LoginSeesBrowseURL) ;;
  verify-bus) PROPERTIES=(SetRunningHoldReleases DaemonReconnectResyncs NoDeadlock) ;;
  *) echo "error: set SKILL to verify-connection or verify-bus" >&2; exit 2 ;;
esac

ONLY=
if [[ ${1:-} == --only ]]; then
  ONLY=${2:?usage: check.sh [--only PROPERTY]}
fi

ROOT=$(git rev-parse --show-toplevel)
SKILL_DIR="$ROOT/.agents/skills/$SKILL"
OUT="$SKILL_DIR/out/model"
WORKERS=${TLC_WORKERS:-auto}

die() { echo "error: $*" >&2; exit 2; }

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
  echo "warning: go.mod has tailscale.com $ts, but the model describes $MODELED_TAILSCALE. Recheck the ll: and lapi: actions in the model against $ts, then update MODELED_TAILSCALE."
fi

# anchor FILE REGEX: TRUE when REGEX (Perl, /s) matches FILE.
anchor() {
  perl -0777 -ne "exit(/$2/s ? 0 : 1)" "$ROOT/$1" && echo TRUE || echo FALSE
}
all() { local v; for v in "$@"; do [[ $v == TRUE ]] || { echo FALSE; return; }; done; echo TRUE; }

# One regex per model constant. A FALSE means the guard is gone from the code,
# or the code moved and the regex needs updating. SKILL.md says how to tell.
APP=internal/ui/app.go
BUS=internal/tsutil/bus.go
WIN=internal/ui/mainwindow.go
POLL=internal/tsutil/poller.go
FILES=internal/tsutil/files.go
FUNC_BODY='(?:(?!\n\}\n).)*?'
FLAG_NAMES=()
flag() { FLAG_NAMES+=("$1"); printf -v "FLAG_$1" %s "$2"; }

flag OfflineClearsEngine "$(anchor $APP 'a\.waiting = nil\s*a\.engine = nil')"
flag OfflineClearsWaiting "$(anchor $APP 'if !online \{\s*\/\/[^\n]*\n\s*a\.waiting = nil')"
flag OfflineIgnoresEngine "$(anchor $APP 'case \*tsutil\.EngineStatus:\s*\/\/[^\n]*\n(?:\s*\/\/[^\n]*\n)*\s*if !a\.online \{\s*return')"
flag WindowClearsEngine "$(anchor $WIN 'if !status\.Online\(\) \{\s*\/\/[^\n]*\n\s*win\.engine = nil')"
flag NeedsAuthPrompts "$(all \
  "$(anchor $APP 'func \(a \*App\) setRunning\('"$FUNC_BODY"'if status\.NeedsAuth\(\) \{\s*gutil\.IdleAdd\(func\(\) \{\s*Confirmation\{')" \
  "$(anchor $APP 'if accept \{\s*a\.app\.ActivateAction\("login", nil\)')" \
  "$(anchor $POLL 'func \(s \*IPNStatus\) NeedsAuth\(\) bool \{\s*return s\.State == ipn\.NeedsLogin')")"
# TRUE when login still waits for Next only after StartLogin returns, or
# when WaitBrowseURL runs fn before taking a cursor. FALSE is subscribe-first.
login_waits_after_start() {
  if [[ $(anchor $APP 'err = tsutil\.StartLogin\(ctx\)\s*if err != nil \{\s*slog\.Error\("failed to start login", "err", err\)\s*fail\(\)\s*return\s*\}\s*for \{\s*status, err := a\.bus\.Next\(ctx\)') == TRUE ]]; then
    echo TRUE
    return
  fi
  if [[ $(anchor $BUS 'func \(b \*Bus\) WaitBrowseURL\(ctx context.Context, fn func\(context.Context\) error\) \(string, error\) \{\s*(?:\/\/[^\n]*\n\s*)*if err := fn\(') == TRUE ]]; then
    echo TRUE
    return
  fi
  echo FALSE
}
flag LoginWaitsAfterStart "$(login_waits_after_start)"
flag SetRunningHolds "$(all \
  "$(anchor $BUS 'func \(b \*Bus\) SetRunning\('"$FUNC_BODY"'case b\.holds <- 1:')" \
  "$(anchor $BUS 'if pending != nil && holds == 0 \{\s*b\.publish\(pending\)')")"
# The release is its own fact. A missing holds <- -1 still takes the hold
# (SetRunningHolds) and leaves it held, so NoDeadlock fails. Folding the
# release into SetRunningHolds encoded "no hold" and the deadlock check passed.
flag SetRunningReleases "$(anchor $BUS 'select \{\s*case <-b\.stopped:\s*case b\.holds <- -1:')"
flag SetRunningResendsOnFail "$(anchor $BUS 'if err != nil \{\s*select \{\s*case b\.resend <- struct\{\}\{\}:')"
flag WatchSendsNoState "$(anchor $BUS 'if connected \|\| !down \{\s*\/\/[^\n]*\n(?:\s*\/\/[^\n]*\n)*\s*down = true\s*if !send\(busEvent\{status: IPNStatus\{State: ipn\.NoState\}\.copy\(\)\}\)')"
flag FilesGatedOnline "$(all \
  "$(anchor $FILES 'func \(r \*filesRun\) online\(\) bool \{\s*latest := r\.f\.Bus\.latest\.Load\(\)\s*return latest != nil && latest\.Online\(\)')" \
  "$(anchor $FILES 'if !r\.online\(\)')")"
flag OfflineIgnoresFiles "$(anchor $APP 'case \*tsutil\.FileStatus:(?:(?!\n\tcase ).)*?\n\t\tif !a\.online \{\n\t\t\treturn\n\t\t\}\n\t\ta\.waiting = status')"

echo "code facts (model constants):"
for k in "${FLAG_NAMES[@]}"; do
  v="FLAG_$k"; printf '  %-26s %s\n' "$k" "${!v}"
done

rm -rf "$OUT" && mkdir -p "$OUT"
cp "$ROOT/.agents/fv/connection/Connection.tla" "$OUT/"

# The bounds, which OVERRIDES can change too.
declare -A BOUNDS=(
  [MaxToggles]=2 [MaxLogins]=2 [MaxDrops]=1 [MaxEngine]=1 [MaxFiles]=1
  [MaxRemovals]=1 [AtomicUI]=FALSE
)

# write_cfg NAME OVERRIDES INVARIANTS...
# OVERRIDES is a comma-separated list of CONSTANT=VALUE, or empty.
write_cfg() {
  local name=$1 overrides=$2; shift 2
  {
    echo "SPECIFICATION Spec"
    echo "CONSTANTS"
    declare -A ov=()
    if [[ -n $overrides ]]; then
      local pair
      IFS=',' read -ra pairs <<<"$overrides"
      for pair in "${pairs[@]}"; do
        ov[${pair%%=*}]=${pair#*=}
      done
    fi
    local k v
    for k in "${!BOUNDS[@]}"; do
      echo "  $k = ${ov[$k]:-${BOUNDS[$k]}}"
    done
    for k in "${FLAG_NAMES[@]}"; do
      v="FLAG_$k"
      echo "  $k = ${ov[$k]:-${!v}}"
    done
    echo "CHECK_DEADLOCK FALSE"
    echo "INVARIANT TypeOK $*"
  } >"$OUT/$name.cfg"
}

# run NAME OVERRIDES INVARIANTS...: prints the violated invariant,
# "none", or "tool-error".
run() {
  local name=$1; shift
  write_cfg "$name" "$@"
  (cd "$OUT" && java -XX:+UseParallelGC -cp "$JAR" tlc2.TLC -config "$name.cfg" \
    -workers "$WORKERS" -metadir "$OUT/meta-$name" -nowarning Connection.tla) >"$OUT/$name.out" 2>&1 || true
  if grep -q '^Model checking completed. No error has been found.' "$OUT/$name.out"; then
    echo none
  elif v=$(grep -oE '^Error: Invariant [A-Za-z]+ is violated' "$OUT/$name.out" | awk '{print $3}'); [[ -n $v ]]; then
    echo "$v"
  else
    echo tool-error
  fi
}

is_known() { local x; for x in "${KNOWN_FINDINGS[@]}"; do [[ ${x%%:*} == "$1" ]] && return 0; done; return 1; }
overrides_of() { local x; for x in "${KNOWN_FINDINGS[@]}"; do [[ ${x%%:*} == "$1" ]] && echo "${x#*:}"; done; return 0; }

expected=()
for p in "${PROPERTIES[@]}"; do is_known "$p" || expected+=("$p"); done
main_overrides=
if [[ -n $ONLY ]]; then
  expected=("$ONLY")
  main_overrides=$(overrides_of "$ONLY")
  KNOWN_FINDINGS=()
fi

status=0
start=$SECONDS
result=$(run main "$main_overrides" "${expected[@]}")
case $result in
  none) echo "PASS  ${expected[*]}" ;;
  tool-error) echo "TOOL ERROR, see $OUT/main.out"; status=2 ;;
  *) echo "FAIL  $result (counterexample: $OUT/main.out)"; status=1 ;;
esac

for entry in "${KNOWN_FINDINGS[@]}"; do
  f=${entry%%:*} overrides=${entry#*:}
  [[ " ${PROPERTIES[*]} " == *" $f "* ]] || continue
  r=$(run "$f-control" "$overrides" "$f")
  case $r in
    none) echo "PASS  $f with $overrides" ;;
    tool-error) echo "TOOL ERROR, see $OUT/$f-control.out"; status=2 ;;
    *) echo "FAIL  $r with $overrides (counterexample: $OUT/$f-control.out)"; [[ $status == 0 ]] && status=1 ;;
  esac
  r=$(run "$f" "" "$f")
  case $r in
    "$f") echo "KNOWN FINDING still present: $f (counterexample: $OUT/$f.out)" ;;
    none) echo "FIXED? $f now passes. Confirm the fix with a test, then remove it from KNOWN_FINDINGS and the findings in MODEL.md and SKILL.md."; status=1 ;;
    tool-error) echo "TOOL ERROR, see $OUT/$f.out"; status=2 ;;
    *) echo "FAIL  $r while checking $f (counterexample: $OUT/$f.out)"; [[ $status == 0 ]] && status=1 ;;
  esac
done
echo "model checked in $((SECONDS - start))s"

# Coverage drift: covered code changed since the sync commit in SKILL.md.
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
