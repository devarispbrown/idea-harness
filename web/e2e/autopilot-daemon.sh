#!/usr/bin/env bash
# Starts a SECOND hermetic demo daemon for the autopilot live check
# (web/e2e/ui-autopilot-live.e2e.ts) and runs one real autopilot flow in it,
# the way scripts/smoke.sh's autopilot pass does: a repository with a commit,
# `idea init` (which turns autopilot on), a check image for the criterion's
# verify command, then `idea new "<idea>" --autopilot` as the only command.
#
# Same hermetic rules as demo-daemon.sh: isolated state dir, non-default port,
# every provider key unset, so the daemon uses the built-in demo provider.
#
# Usage: autopilot-daemon.sh <workdir> <port>
# Writes <workdir>/daemon.pid and <workdir>/env, then exits 0 once the run has
# finished and merged. Needs Docker (the verify command runs in alpine:3).
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
WORK="${1:?usage: autopilot-daemon.sh <workdir> <port>}"
PORT="${2:?usage: autopilot-daemon.sh <workdir> <port>}"
IDEA="${IDEA_BIN:-$ROOT/bin/idea}"

[ -x "$IDEA" ] || { echo "autopilot-daemon: $IDEA is not built; run 'make build' first" >&2; exit 1; }

while IFS='=' read -r name _; do
  case "$name" in *_API_KEY | OLLAMA_HOST) unset "$name" ;; esac
done < <(env)

rm -rf "$WORK"
mkdir -p "$WORK/state" "$WORK/project"
export IDEA_HARNESS_STATE="$WORK/state"
export IDEA_HARNESS_ADDR="127.0.0.1:$PORT"

"$IDEA" daemon >"$WORK/state/daemon.log" 2>&1 &
echo $! >"$WORK/daemon.pid"

deadline=$((SECONDS + 15))
until "$IDEA" daemon status 2>/dev/null | grep -q running; do
  if [ "$SECONDS" -ge "$deadline" ]; then
    echo "autopilot-daemon: daemon did not start" >&2
    cat "$WORK/state/daemon.log" >&2
    exit 1
  fi
  sleep 0.1
done

cd "$WORK/project"
git init -q
git config user.name "idea-harness-e2e"
git config user.email "e2e@example.invalid"
git checkout -q -b main
printf 'seed\n' >seed.txt
git add seed.txt
git commit -q -m "seed"
"$IDEA" init >/dev/null
grep -q 'enabled: true' .idea-harness/harness.yaml || { echo "autopilot-daemon: idea init did not turn autopilot on" >&2; exit 1; }
# A merge refuses over uncommitted changes, and `idea init` leaves the state
# directory untracked.
printf '.idea-harness/\n' >>.git/info/exclude
# The demo PRD's first criterion has a verify command; it runs in the check
# sandbox, which needs an image.
sed -i.bak 's/^check: {}$/check: {image: alpine:3}/' .idea-harness/harness.yaml
rm -f .idea-harness/harness.yaml.bak

"$IDEA" new "A shared shopping list" --autopilot >"$WORK/new.log" 2>&1 || { cat "$WORK/new.log" >&2; exit 1; }

deadline=$((SECONDS + 30))
# Captured, then grepped: `grep -q` on a pipe can fail the pipeline with
# SIGPIPE under pipefail (see scripts/smoke.sh).
merged() {
  local out
  out=$(git log --oneline main 2>/dev/null) || return 1
  printf '%s' "$out" | grep -q 'Merge idea/'
}
until merged; do
  if [ "$SECONDS" -ge "$deadline" ]; then
    echo "autopilot-daemon: the release was not merged" >&2
    cat "$WORK/new.log" >&2
    exit 1
  fi
  sleep 0.5
done

cat >"$WORK/env" <<ENV
IDEA_HARNESS_STATE=$WORK/state
IDEA_HARNESS_ADDR=$IDEA_HARNESS_ADDR
PROJECT_DIR=$WORK/project
ENV
echo "autopilot daemon on http://$IDEA_HARNESS_ADDR/"
