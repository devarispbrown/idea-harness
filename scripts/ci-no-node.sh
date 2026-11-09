#!/usr/bin/env bash
# `make ci-no-node`: ci.yml's compile-no-node job, run locally. A clean
# checkout must build, vet and test with no Node toolchain present, and the
# binary it installs must serve the UI. That cannot be checked on a developer
# machine with Node on PATH, so it runs in the same golang image the job uses
# (read from ci.yml), via the host's Docker.
#
# The checkout is mounted read-only at its own path, plus the git common dir
# when it lives elsewhere (a `git worktree`), so Go's VCS stamping finds the
# repository exactly as it does in CI. Module and build caches are named
# volumes, so only the first run downloads the module graph.
#
# Docker not reachable: fails, unless CI_ALLOW_NO_DOCKER=1, which skips loudly.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

IMAGE="$(awk '/^[[:space:]]*container:[[:space:]]*golang:/ { print $2; exit }' .github/workflows/ci.yml)"
[ -n "$IMAGE" ] || { echo "ci-no-node: no golang container image found in .github/workflows/ci.yml"; exit 1; }

if ! { command -v docker >/dev/null 2>&1 && docker info >/dev/null 2>&1; }; then
  if [ "${CI_ALLOW_NO_DOCKER:-}" = 1 ]; then
    echo "ci-no-node: SKIPPED -- Docker is not reachable (CI_ALLOW_NO_DOCKER=1). The tag workflow runs it."
    exit 0
  fi
  echo "ci-no-node: FAILED -- Docker is not reachable, so neither this gate nor the container-backed"
  echo "Go tests (listed as SKIPPED by go test above) ran. Start Docker, or set CI_ALLOW_NO_DOCKER=1."
  exit 1
fi

mounts=(-v "$ROOT:$ROOT:ro")
common="$(git rev-parse --path-format=absolute --git-common-dir)"
case "$common/" in
  "$ROOT"/*) ;;
  *) mounts+=(-v "$common:$common:ro") ;;
esac

echo "ci-no-node: $IMAGE"
docker run --rm "${mounts[@]}" -w "$ROOT" \
  -v idea-harness-ci-gomod:/go/pkg/mod \
  -v idea-harness-ci-gobuild:/root/.cache/go-build \
  "$IMAGE" bash -euc '
    ! command -v node || { echo "node is on PATH; this gate must run without it"; exit 1; }
    ! command -v pnpm || { echo "pnpm is on PATH; this gate must run without it"; exit 1; }
    git config --global --add safe.directory "*"
    go build ./...
    go vet ./...
    go test ./...
    bash scripts/ci-serves-ui.sh
  '
