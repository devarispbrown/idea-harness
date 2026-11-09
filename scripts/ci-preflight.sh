#!/usr/bin/env bash
# Preflight and summary for `make ci`, the everyday gate (CONTRIBUTING.md).
#
#   scripts/ci-preflight.sh            before the gates: tool versions, pins, hook, Docker
#   scripts/ci-preflight.sh --summary  after them: what passed, what was not run, and why
#
# GitHub Actions runs only on release tags, so a green `make ci` is the only
# check most commits get. The tag run uses the versions pinned in
# .github/workflows/ci.yml; a local toolchain on a different Go minor or Node
# or pnpm major can pass here and fail there, so a mismatch fails unless
# CI_ALLOW_TOOL_DRIFT=1. The pins are read from ci.yml rather than repeated
# here, so bumping one there is the whole change.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"
WF=.github/workflows/ci.yml

red() { printf '\033[31m%s\033[0m\n' "$*"; }
yellow() { printf '\033[33m%s\033[0m\n' "$*"; }

# Jobs and legs of the tag workflow that `make ci` does not reproduce. Printed
# both before and after, so a green run never reads as "everything ran".
not_run_locally() {
  cat <<'EOF'
Not run by make ci (the tag workflow runs them):
  release         publishes; needs the tag push's OIDC token and contents: write
  agent-contract  pulls the 5.4 GB pinned Hermes image (run it by hand:
                  IDEA_AGENT_CONTRACT_IMAGE=pinned go test ./internal/executor/ -run TestAgentContractAgainstThePinnedImage)
  agent           opt-in real-model tier; needs repository secrets (workflow_dispatch only)
  macos amd64     needs an Intel Mac; this machine runs the native leg only
EOF
}

docker_up() { command -v docker >/dev/null 2>&1 && docker info >/dev/null 2>&1; }

if [ "${1:-}" = "--summary" ]; then
  echo
  echo "make ci: every gate passed."
  not_run_locally
  if ! docker_up; then
    yellow "Docker was not reachable (CI_ALLOW_NO_DOCKER=1): the container-backed tests listed as"
    yellow "SKIPPED above and the ci-no-node gate did NOT run. The tag workflow runs them."
  fi
  exit 0
fi

# The first `key: "value"` after a line matching $1 (ci.yml's own pins).
pin_after() {
  awk -v anchor="$1" -v key="$2" '
    $0 ~ anchor { armed = 1 }
    armed && $0 ~ "^[[:space:]]*" key ":" {
      sub("^[^:]*:[[:space:]]*", ""); gsub(/["'\'']/, ""); sub(/[[:space:]]*#.*/, ""); print; exit
    }' "$WF"
}
go_pin="$(pin_after 'actions/setup-go' 'go-version')"
node_pin="$(pin_after 'actions/setup-node' 'node-version')"
pnpm_pin="$(pin_after 'pnpm/action-setup' 'version')"

fail=0
need() {
  if ! command -v "$1" >/dev/null 2>&1; then
    red "missing: $1 ($2)"
    fail=1
  fi
}
need go "the Go toolchain"
need node "Node.js, for the web build and tests"
need pnpm "pnpm, for the web build (corepack enable)"
need python3 "python3, for scripts/ci-test-summary.py"
need git "git"
[ "$fail" = 0 ] || exit 1

go_have="$(go env GOVERSION | sed -E 's/^go//')"
node_have="$(node -p 'process.versions.node')"
pnpm_have="$(cd web && pnpm --version)"
if docker_up; then
  docker_have="$(docker version --format '{{.Server.Version}}' 2>/dev/null || echo '?')"
else
  docker_have="not reachable"
fi

echo "make ci toolchain ($(uname -s)/$(uname -m)):"
printf '  %-8s %-14s ci.yml pins %s\n' go "$go_have" "$go_pin"
printf '  %-8s %-14s ci.yml pins %s\n' node "$node_have" "$node_pin"
printf '  %-8s %-14s ci.yml pins %s\n' pnpm "$pnpm_have" "$pnpm_pin"
printf '  %-8s %s\n' docker "$docker_have"
printf '  %-8s %s\n' python3 "$(python3 -c 'import platform; print(platform.python_version())')"

drift=()
# Go: the pin is a minor ("1.25"); compare major.minor.
[ "$(echo "$go_have" | cut -d. -f1-2)" = "$go_pin" ] || drift+=("go $go_have is not $go_pin.x")
[ "${node_have%%.*}" = "${node_pin%%.*}" ] || drift+=("node $node_have is not ${node_pin%%.*}.x")
[ "${pnpm_have%%.*}" = "${pnpm_pin%%.*}" ] || drift+=("pnpm $pnpm_have is not ${pnpm_pin%%.*}.x")
if [ "${#drift[@]}" -gt 0 ]; then
  for d in "${drift[@]}"; do
    if [ "${CI_ALLOW_TOOL_DRIFT:-}" = 1 ]; then yellow "toolchain drift (allowed by CI_ALLOW_TOOL_DRIFT=1): $d"; else red "toolchain drift: $d"; fi
  done
  if [ "${CI_ALLOW_TOOL_DRIFT:-}" != 1 ]; then
    red "The tag workflow uses ci.yml's pins, so a pass here would not predict a pass there."
    red "Switch toolchains (e.g. nvm use ${node_pin%%.*}), or set CI_ALLOW_TOOL_DRIFT=1 to run anyway."
    exit 1
  fi
fi

if [ "$(git config --get core.hooksPath || true)" != ".githooks" ]; then
  yellow "warning: the pre-push hook is not installed, so a push will not run make ci."
  yellow "         Install it once: git config core.hooksPath .githooks"
fi

if ! docker_up; then
  if [ "${CI_ALLOW_NO_DOCKER:-}" = 1 ]; then
    yellow "Docker is not reachable (CI_ALLOW_NO_DOCKER=1): the container-backed Go tests will skip"
    yellow "(listed by name after go test) and ci-no-node will not run."
  else
    red "Docker is not reachable: the container-backed Go tests will skip (listed by name after"
    red "go test) and ci-no-node cannot run, so make ci will FAIL at ci-no-node."
    red "Start Docker, or set CI_ALLOW_NO_DOCKER=1 to accept the gap."
  fi
fi

not_run_locally
echo
