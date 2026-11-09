#!/usr/bin/env bash
# The gate compile-no-node exists for (DX audit, BROKEN_CANONICAL_INSTALL): the
# binary a clean checkout produces must actually run and serve the UI route,
# not merely compile. Run by ci.yml's compile-no-node job and, inside the same
# golang image, by `make ci-no-node` -- one script, so the two cannot drift.
set -euo pipefail

go install ./cmd/idea
IDEA_HARNESS_STATE="$(mktemp -d)"
export IDEA_HARNESS_STATE
export IDEA_HARNESS_ADDR="${IDEA_HARNESS_ADDR:-127.0.0.1:18787}"
"$(go env GOPATH)/bin/idea" daemon >"$IDEA_HARNESS_STATE/daemon.log" 2>&1 &
DAEMON_PID=$!
trap 'kill "$DAEMON_PID" 2>/dev/null || true' EXIT
for _ in $(seq 1 50); do
  curl -fsS -o /dev/null "http://$IDEA_HARNESS_ADDR/" && break
  sleep 0.2
done
page="$IDEA_HARNESS_STATE/index.html"
code=$(curl -s -o "$page" -w '%{http_code}' "http://$IDEA_HARNESS_ADDR/")
test "$code" = "200" || { echo "GET / returned $code"; cat "$IDEA_HARNESS_STATE/daemon.log"; exit 1; }
grep -q 'id="root"' "$page" || { echo "served page has no app root"; exit 1; }
grep -q 'name="idea-token"' "$page" || { echo "token was not injected"; exit 1; }
echo "installed binary serves the UI"
