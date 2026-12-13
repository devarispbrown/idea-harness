#!/usr/bin/env bash
# One real-model autopilot run, end to end, on a small Go project in a throwaway
# state directory: idea new --autopilot, then what the person sees (next, status,
# inbox, run, release), then the release is merged and the result is tested.
#
# The models are chosen per run, never hard-coded:
#   --model provider/model         every role (default_model). Any provider:
#                                  ollama/<local model>, anthropic/…, openai/…, …
#   --agent-model provider/model   the coding agent (executor.model); default --model
#   --role ROLE=provider/model     one role only (repeatable), e.g.
#                                  --role adversarial_reviewer=anthropic/claude-sonnet-5
#   --list [provider]              print a provider's live models and exit
#                                  (default ollama: what is installed locally)
# With no --model (and no IDEA_MODEL) on a terminal, it offers the installed
# Ollama models to pick from.
#
# The coding agent:
#   --executor hermes              (default) the digest-pinned Hermes image; works
#                                  with any provider, Ollama included
#   --executor acp --acp-image IMG --acp-command 'CMD'
#                                  an ACP agent such as Claude Code; it talks to its
#                                  own vendor, so it needs that vendor's key
#   --agent-toolchain go           hermes only: the pinned Hermes image has no project
#                                  toolchain, so an agent writing Go cannot run
#                                  `go test`. This builds a local image FROM the
#                                  pinned one with Go added (idea-local/hermes-go:<ver>)
#                                  and uses it as executor.image. Needs Docker; the
#                                  first build pulls the Hermes image (several GB).
#
# Limits and shape:
#   --cap USD (default 2)  --minutes N (default 30; 90 for ollama)
#   --rounds N (default 3)  --auto-merge (default: off, so the run stops at the
#   release and the script approves it)  --out DIR  --idea BIN (default: builds one)
#
# Spend: local models (Ollama, anything on localhost) cost nothing; hosted ones
# are billed to your key, bounded by --cap. Not part of `make ci`.
set -uo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
MODEL="${IDEA_MODEL:-}"
AGENT_MODEL="${IDEA_AGENT_MODEL:-}"
ROLES=()
EXECUTOR=hermes
ACP_IMAGE=""
ACP_COMMAND=""
AGENT_TOOLCHAIN=""
CAP=2
MINUTES=""
ROUNDS=3
AUTO_MERGE=false
OUT=""
IDEA=""
LIST=""

die() { echo "autopilot-real: $*" >&2; exit 2; }
need() { [ $# -ge 2 ] && [ -n "$2" ] || die "$1 needs a value"; }

while [ $# -gt 0 ]; do
  case "$1" in
    --model) need "$@"; MODEL="$2"; shift 2 ;;
    --agent-model) need "$@"; AGENT_MODEL="$2"; shift 2 ;;
    --role) need "$@"; ROLES+=("$2"); shift 2 ;;
    --executor) need "$@"; EXECUTOR="$2"; shift 2 ;;
    --acp-image) need "$@"; ACP_IMAGE="$2"; shift 2 ;;
    --acp-command) need "$@"; ACP_COMMAND="$2"; shift 2 ;;
    --agent-toolchain) need "$@"; AGENT_TOOLCHAIN="$2"; shift 2 ;;
    --cap) need "$@"; CAP="$2"; shift 2 ;;
    --minutes) need "$@"; MINUTES="$2"; shift 2 ;;
    --rounds) need "$@"; ROUNDS="$2"; shift 2 ;;
    --auto-merge) AUTO_MERGE=true; shift ;;
    --out) need "$@"; OUT="$2"; shift 2 ;;
    --idea) need "$@"; IDEA="$2"; shift 2 ;;
    --list)
      LIST=ollama
      if [ $# -ge 2 ] && [ "${2#-}" = "$2" ]; then LIST="$2"; shift; fi
      shift ;;
    -h|--help) sed -n '2,36p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) die "unknown argument: $1 (see --help)" ;;
  esac
done

case "$EXECUTOR" in
  hermes) ;;
  acp) [ -n "$ACP_IMAGE" ] && [ -n "$ACP_COMMAND" ] || die "--executor acp needs --acp-image and --acp-command" ;;
  *) die "--executor must be hermes or acp" ;;
esac

case "$AGENT_TOOLCHAIN" in
  "") ;;
  go) [ "$EXECUTOR" = hermes ] || die "--agent-toolchain applies to --executor hermes (for acp, bring an image that has the toolchain)" ;;
  *) die "--agent-toolchain supports: go" ;;
esac

# A local image FROM the pinned Hermes image with the Go toolchain copied in.
# The pin is read from the code (internal/executor/verify.go), so the derived
# image follows it. The agent container's root is read-only and its /tmp is a
# noexec tmpfs, so `go test` could not run the binaries it builds there: Go's
# temp files and caches go under /tmp/agent-home, the writable bind mount the
# executor gives a Hermes agent as its HOME.
AGENT_IMAGE=""
build_toolchain_image() {
  command -v docker >/dev/null 2>&1 || die "--agent-toolchain needs Docker"
  local base gover tag goimg plat
  base="$(sed -n 's/^const defaultHermesImage = "\(.*\)"$/\1/p' "$ROOT/internal/executor/verify.go")"
  [ -n "$base" ] || die "could not read the pinned Hermes image from internal/executor/verify.go"
  gover="1.25"
  # The Go image is pinned by digest (the multi-arch index, as looked up with
  # `docker image inspect golang:1.25-bookworm`), so the toolchain copied in is
  # fixed. Both stages use the daemon's own platform.
  goimg="golang:$gover-bookworm@sha256:3b4a11519ad929d1e1d261a12cff056f0c85b735253d7d861346b9c6f8b36437"
  plat="$(docker version --format '{{.Server.Os}}/{{.Server.Arch}}' 2>/dev/null)"
  [ -n "$plat" ] || die "cannot ask Docker for its platform"
  tag="idea-local/hermes-go:$(echo "${base%%@*}" | sed 's/.*://')-go$gover"
  echo "autopilot-real: building $tag (FROM the pinned Hermes image + Go $gover)" >&2
  docker build -q -t "$tag" - >/dev/null <<DOCKERFILE || die "docker build failed"
FROM --platform=$plat $goimg AS gotool
FROM --platform=$plat $base
COPY --from=gotool /usr/local/go /usr/local/go
ENV PATH=/usr/local/go/bin:\$PATH TMPDIR=/tmp/agent-home GOCACHE=/tmp/agent-home/.gocache GOPATH=/tmp/agent-home/go GOTOOLCHAIN=local GOFLAGS=-buildvcs=false
DOCKERFILE
  docker run --rm --entrypoint go "$tag" version >&2 || die "go does not run inside $tag"
  AGENT_IMAGE="$tag"
}
[ "$AGENT_TOOLCHAIN" = go ] && build_toolchain_image

case "$IDEA" in ""|/*) ;; *) IDEA="$(pwd)/$IDEA" ;; esac
if [ -z "$IDEA" ]; then
  IDEA="$ROOT/bin/idea"
  (cd "$ROOT" && go build -o "$IDEA" ./cmd/idea) || die "build failed"
fi

[ -n "$OUT" ] || OUT="$ROOT/.smoke/autopilot-real-$$"
# Never delete a directory this script did not make: --out must be new or
# empty, or an earlier run's results (it holds state/ and project/).
if [ -d "$OUT" ] && [ -n "$(ls -A "$OUT" 2>/dev/null)" ]; then
  [ -d "$OUT/state" ] && [ -d "$OUT/project" ] || die "--out $OUT exists and is not an earlier run's results; pick a new directory"
  rm -rf "$OUT"
fi
mkdir -p "$OUT/state" "$OUT/project"
OUT="$(cd "$OUT" && pwd)"
export IDEA_HARNESS_STATE="$OUT/state"
export IDEA_HARNESS_ADDR="127.0.0.1:$((23000 + ($$ % 2000)))"

start_daemon() { "$IDEA" daemon >>"$OUT/state/daemon.log" 2>&1 & echo $!; }
wait_up() { for _ in $(seq 1 100); do "$IDEA" daemon status 2>/dev/null | grep -q running && return 0; sleep 0.2; done; return 1; }
DPID=$(start_daemon)
trap '"$IDEA" daemon stop >/dev/null 2>&1 || kill "$DPID" 2>/dev/null || true' EXIT
wait_up || die "daemon did not start (log: $OUT/state/daemon.log)"

cd "$OUT/project"
git init -q -b main
git config user.email smoke@example.invalid; git config user.name smoke
"$IDEA" init > "$OUT/init.txt" 2>&1 || die "idea init failed: $(cat "$OUT/init.txt")"

if [ -n "$LIST" ]; then
  "$IDEA" setup model ls "$LIST"
  exit $?
fi

if [ -z "$MODEL" ]; then
  [ -t 0 ] || die "no model: pass --model provider/model (or IDEA_MODEL); --list shows the local Ollama models"
  choices=()
  while IFS= read -r m; do choices+=("$m"); done < <("$IDEA" setup model ls ollama 2>/dev/null | sed -n 's/^  \(ollama\/.*\)$/\1/p')
  [ ${#choices[@]} -gt 0 ] || die "no Ollama models found; pass --model provider/model"
  echo "Pick a model for every role (Ollama, installed locally):"
  PS3="model #: "
  select m in "${choices[@]}"; do [ -n "$m" ] && { MODEL="$m"; break; }; done
  [ -n "$MODEL" ] || die "no model picked"
fi
[ -n "$AGENT_MODEL" ] || AGENT_MODEL="$MODEL"
case "$MODEL$AGENT_MODEL" in
  */*) ;;
  *) die "models are provider/model, e.g. ollama/qwen3:8b or anthropic/claude-sonnet-5" ;;
esac
if [ -z "$MINUTES" ]; then
  case "$AGENT_MODEL" in ollama/*) MINUTES=90 ;; *) MINUTES=30 ;; esac
fi

# Ollama: the model must be installed, or the first call fails minutes in.
for m in "$MODEL" "$AGENT_MODEL" "${ROLES[@]+"${ROLES[@]#*=}"}"; do
  case "$m" in
    ollama/*)
      "$IDEA" setup model ls ollama 2>/dev/null | grep -qxF "  $m" \
        || die "$m is not installed in Ollama (ollama pull ${m#ollama/}), or Ollama is not running"
      ;;
  esac
done

cat > go.mod <<'EOF'
module example.com/todo

go 1.22
EOF
mkdir -p todo cmd/todo
cat > todo/todo.go <<'EOF'
// Package todo keeps a list of tasks in memory.
package todo

import "errors"

// Item is one task.
type Item struct {
	ID    int
	Title string
	Done  bool
}

// List holds items in insertion order.
type List struct {
	items  []Item
	nextID int
}

// ErrNotFound is returned for an unknown id.
var ErrNotFound = errors.New("todo: not found")

// Add appends a new item and returns it.
func (l *List) Add(title string) Item {
	l.nextID++
	it := Item{ID: l.nextID, Title: title}
	l.items = append(l.items, it)
	return it
}

// Complete marks the item done.
func (l *List) Complete(id int) error {
	for i := range l.items {
		if l.items[i].ID == id {
			l.items[i].Done = true
			return nil
		}
	}
	return ErrNotFound
}

// All returns a copy of every item.
func (l *List) All() []Item {
	return append([]Item(nil), l.items...)
}
EOF
cat > todo/todo_test.go <<'EOF'
package todo

import "testing"

func TestAddAndComplete(t *testing.T) {
	var l List
	it := l.Add("write docs")
	if err := l.Complete(it.ID); err != nil {
		t.Fatal(err)
	}
	if !l.All()[0].Done {
		t.Fatal("not done")
	}
	if err := l.Complete(99); err != ErrNotFound {
		t.Fatalf("got %v", err)
	}
}
EOF
cat > cmd/todo/main.go <<'EOF'
// Command todo is a tiny demo CLI over package todo.
package main

import (
	"fmt"
	"os"

	"example.com/todo/todo"
)

func main() {
	var l todo.List
	for _, a := range os.Args[1:] {
		l.Add(a)
	}
	for _, it := range l.All() {
		fmt.Printf("%d %s\n", it.ID, it.Title)
	}
}
EOF
git add -A && git commit -qm "initial"

# Choose the models and the agent the way a person does, through the CLI.
{
  "$IDEA" setup model set "$MODEL"
  for r in "${ROLES[@]+"${ROLES[@]}"}"; do
    "$IDEA" setup model set "${r#*=}" --role "${r%%=*}" || die "bad --role $r"
  done
  if [ "$EXECUTOR" = acp ]; then
    "$IDEA" setup executor --kind acp --image "$ACP_IMAGE" --acp-command "$ACP_COMMAND" --model "$AGENT_MODEL" --yes
  else
    "$IDEA" setup executor ${AGENT_IMAGE:+--image "$AGENT_IMAGE"} --model "$AGENT_MODEL" --yes
  fi
} > "$OUT/setup.txt" 2>&1 || die "setup failed: $(tail -5 "$OUT/setup.txt")"

# The run's limits. setup wrote the model and executor; replace any budget: or
# autopilot: block init wrote, then add this run's.
awk '/^[^ #]/ { skip = ($1 == "budget:" || $1 == "autopilot:") } !skip' \
  .idea-harness/harness.yaml > "$OUT/harness.tmp" && mv "$OUT/harness.tmp" .idea-harness/harness.yaml
cat >> .idea-harness/harness.yaml <<YAML
budget:
    default_initiative_usd: $CAP
autopilot:
    enabled: true
    auto_merge: $AUTO_MERGE
    max_rounds_per_task: $ROUNDS
    max_release_minutes: $MINUTES
YAML
"$IDEA" config validate > "$OUT/validate.txt" 2>&1 || die "config invalid: $(cat "$OUT/validate.txt")"
"$IDEA" doctor > "$OUT/doctor.txt" 2>&1
cp .idea-harness/harness.yaml "$OUT/harness.yaml"

# Restart so the daemon reads the finished harness.yaml. Wait for the old one to
# be gone first: it answers status during its graceful shutdown, and a new one
# started then fails to bind, leaving the next command to auto-start a daemon
# this script would not stop.
"$IDEA" daemon stop >/dev/null 2>&1 || kill "$DPID" 2>/dev/null
for _ in $(seq 1 150); do "$IDEA" daemon status >/dev/null 2>&1 || break; sleep 0.2; done
"$IDEA" daemon status >/dev/null 2>&1 && die "the daemon did not stop"
DPID=$(start_daemon)
wait_up || die "daemon did not restart (log: $OUT/state/daemon.log)"

echo "models: default $MODEL · agent $AGENT_MODEL ($EXECUTOR)${ROLES[*]+ · roles ${ROLES[*]}} · cap \$$CAP · $MINUTES min"
start=$(date +%s)
"$IDEA" new "Add removal and filtering to package todo. List gets Remove(id int) error, which deletes the item with that id and returns ErrNotFound for an unknown id, and Pending() []Item, which returns a copy of the items not yet done, in insertion order. Ids are never reused after a Remove. The cmd/todo CLI gets a --pending flag: todo --pending a b c adds the arguments, completes the first one, and prints only the pending items as <id> <title>, one per line. Add unit tests for Remove and Pending, including the unknown-id and id-reuse cases." --autopilot > "$OUT/new.txt" 2>&1
echo "new exit $? after $(( $(date +%s) - start ))s" | tee -a "$OUT/new.txt"

step() { local name="$1"; shift; "$@" > "$OUT/$name.txt" 2>&1; echo "$name exit $?" >> "$OUT/$name.txt"; }
bounded() { local secs="$1"; shift; perl -e 'alarm shift; exec @ARGV' "$secs" "$@"; }
step next-before "$IDEA" next
step status-before "$IDEA" status
step inbox-before "$IDEA" inbox
step run-before bounded 120 "$IDEA" run
step watch bounded 90 "$IDEA" watch --json < /dev/null
step release "$IDEA" release show
if [ "$AUTO_MERGE" = false ]; then
  step release-approve "$IDEA" release approve
fi
step next-after "$IDEA" next
step status-after "$IDEA" status
step inbox-after "$IDEA" inbox
git log --oneline --graph --all > "$OUT/gitlog.txt" 2>&1
git status --short > "$OUT/gitstatus.txt" 2>&1
step gotest sh -c 'go vet ./... && go test ./...'
step cli go run ./cmd/todo --pending a b c

echo "results: $OUT"
for f in new next-before release-approve next-after status-after gotest cli; do
  [ -f "$OUT/$f.txt" ] && printf '  %-16s %s\n' "$f" "$(tail -1 "$OUT/$f.txt")"
done
