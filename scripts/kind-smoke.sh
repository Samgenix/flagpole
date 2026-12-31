#!/usr/bin/env bash
# Smoke test for the kind cluster started by `make kind-up`:
#   1. a demo pod's container does not start while its agent is not ready;
#   2. a config change applied by an owner reaches every demo pod, with no
#      container restarting, and the same change by a non-owner is refused;
#   3. the status page lists every pod at the new version.
# Exits non-zero at the first check that fails.
set -euo pipefail

K="kubectl --context kind-flagpole -n flagpole"
SERVER=http://127.0.0.1:18080 # ports from kind/cluster.yaml
PAGE=http://127.0.0.1:13000

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

# One line per demo pod: its name and how often its two containers restarted.
restarts() {
  $K get pods -l app=demo -o jsonpath='{range .items[*]}{.metadata.name} agent={.status.initContainerStatuses[0].restartCount} demo={.status.containerStatuses[0].restartCount}{"\n"}{end}'
}

echo "1. The demo container waits for its agent"
# The demo Deployment again, as one pod whose agent is pointed at a server
# that does not exist. Its agent can never sync, so it never becomes ready.
$K delete deployment demo-blocked --ignore-not-found >/dev/null
trap '$K delete deployment demo-blocked --ignore-not-found --wait=false >/dev/null; rm -rf "${dir:-}"' EXIT
sed -e 's/name: demo$/name: demo-blocked/' \
  -e 's/app: demo }/app: demo-blocked }/' \
  -e 's/replicas: 5/replicas: 1/' \
  -e 's#http://server:8080#http://no-such-server:8080#' \
  k8s/demo.yaml | $K apply -f - >/dev/null

agent_running() {
  $K get pods -l app=demo-blocked -o jsonpath='{.items[0].status.initContainerStatuses[0].state.running.startedAt}' 2>/dev/null
}
for _ in $(seq 30); do
  [ -n "$(agent_running)" ] && break
  sleep 1
done
[ -n "$(agent_running)" ] || fail "the blocked pod's agent did not start within 30s"
sleep 10 # time in which the demo container would start if nothing held it back

state=$($K get pods -l app=demo-blocked -o jsonpath='{.items[0].status.initContainerStatuses[0].started} {.items[0].status.containerStatuses[0].state.waiting.reason}')
[ "$state" = "false PodInitializing" ] ||
  fail "blocked pod: agent started / demo waiting reason = '$state', want 'false PodInitializing'"
echo "   10s after its agent started without a server to sync from, the demo container is still waiting (PodInitializing)"

echo "2. A change reaches every demo pod"
pods=$($K get pods -l app=demo -o jsonpath='{.items[*].metadata.name}')
count=$(wc -w <<<"$pods" | tr -d ' ')
[ "$count" -ge 2 ] || fail "found $count demo pods; run 'make kind-up' first"
before=$(restarts)

greeting="hello-$(date +%s)" # a value no earlier run has written
# A token for a person named kind-smoke, made by the server binary inside its
# own pod. It is kept in a variable and never printed.
token=$($K exec deploy/server -- /app -new-token kind-smoke 2>/dev/null)
[ -n "$token" ] || fail "could not create an API token in the server pod"
dir=$(mktemp -d)
mkdir "$dir/demo"
printf 'owners:\n  - kind-smoke\n' >"$dir/demo/owners.yaml"
printf 'schema:\n  type: string\nvalue: %s\n' "$greeting" >"$dir/demo/greeting.yaml"

stranger=$($K exec deploy/server -- /app -new-token kind-smoke-stranger 2>/dev/null)
if FLAGPOLE_TOKEN=$stranger go run ./cmd/flagpole apply -server "$SERVER" "$dir" >/dev/null 2>&1; then
  fail "a person who is not an owner of demo was allowed to change it"
fi
echo "   a change by a non-owner was refused"

reply=$(FLAGPOLE_TOKEN=$token go run ./cmd/flagpole apply -server "$SERVER" "$dir") ||
  fail "flagpole apply was refused (is demo owned by someone other than kind-smoke?)"
seq=$(sed -nE 's/.*greeting is now version ([0-9]+).*/\1/p' <<<"$reply")
[ -n "$seq" ] || fail "apply did not report a new version: $reply"
echo "   applied demo/greeting = $greeting as version $seq"

# Ask each pod directly, through the Kubernetes API server's proxy to that pod.
start=$(date +%s)
for pod in $pods; do
  until [ "$($K get --raw "/api/v1/namespaces/flagpole/pods/$pod:8000/proxy/")" = "$greeting" ]; do
    [ $(($(date +%s) - start)) -lt 30 ] || fail "$pod does not serve $greeting 30s after the change"
    sleep 1
  done
  echo "   $pod serves $greeting"
done
echo "   all $count pods within $(($(date +%s) - start))s of the write"

[ "$(restarts)" = "$before" ] || fail "a container restarted during the change:"$'\n'"$(restarts)"
echo "   no container restarted"

echo "3. The status page lists every pod at version $seq"
curl -fsS "$PAGE" | grep -q "flagpole status" || fail "the status page at $PAGE does not load"
for pod in $pods; do
  want="\"pod\":\"$pod\",\"tenants\":\[\"demo\"\],\"cursor\":$seq,\"last_seen\":\"[^\"]*\",\"stale\":false"
  until curl -fsS "$PAGE/api/fleet" | grep -q "$want"; do
    [ $(($(date +%s) - start)) -lt 45 ] || fail "the status page does not show $pod at version $seq"
    sleep 1
  done
done
echo "   $count of $count pods listed at version $seq, none stale"

echo "PASS"
