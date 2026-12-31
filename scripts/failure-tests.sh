#!/usr/bin/env bash
# The three failure tests, on a kind cluster this script creates and deletes
# (named flagpole-failure, on its own ports, so `make kind-up`'s cluster can
# stay up beside it):
#   1. Backend down. The server and the object store are scaled to zero. For
#      three poll intervals every demo pod, Go and Node, keeps answering with
#      its config; every agent reports that its polls fail and stays ready;
#      no container restarts.
#   2. Agent killed. With the backend still down, one pod's agent process is
#      killed with SIGKILL. The service in that pod is asked several times a
#      second and never fails; Kubernetes restarts the agent, which becomes
#      ready from the file it left behind.
#   3. New pod, server down. The backend comes back, then the server alone is
#      stopped and one pod is deleted. Its replacement starts with an empty
#      file, fills it from the snapshot and serves the config. With the
#      server back, every pod (the one whose agent was killed too) takes a
#      new change.
#   4. Bad config. scripts/kind-smoke-badconfig.sh: a config that makes the
#      service unhealthy stops at the first stage and is rolled back.
# Postgres is left running throughout: agents and services never talk to it,
# only to the server, and in this demo cluster its data is in the pod, so
# deleting the pod would delete every config.
# Takes about ten minutes. Exits non-zero at the first check that fails.
set -euo pipefail

# Exported, so that the `make kind-up` below builds this cluster too.
export CLUSTER=${CLUSTER:-flagpole-failure} SERVER_PORT=${SERVER_PORT:-28080} PAGE_PORT=${PAGE_PORT:-23000}
. "$(dirname "$0")/lib.sh"
[ "$CLUSTER" != flagpole ] || fail "refusing to run on the cluster named flagpole: this script deletes its cluster"

echo "0. A fresh cluster"
kind delete cluster --name "$CLUSTER" >/dev/null 2>&1
finish() {
  code=$?
  # On a failure, show what the cluster looked like before it goes.
  [ $code -eq 0 ] || $K get pods -o wide 2>&1 | sed 's/^/   /' >&2 || true
  rm -rf "${dir:-}"
  kind delete cluster --name "$CLUSTER" >/dev/null 2>&1 || true
  exit $code
}
trap finish EXIT
log=$(mktemp)
make kind-up >"$log" 2>&1 || {
  tail -20 "$log" >&2
  fail "'make kind-up' failed for cluster $CLUSTER; its last lines are above"
}
rm -f "$log"

pods=$($K get pods -l 'app in (demo, demo-node)' -o jsonpath='{.items[*].metadata.name}')
total=$(wc -w <<<"$pods" | tr -d ' ')
go_pods=$($K get pods -l app=demo -o jsonpath='{.items[*].metadata.name}')
echo "   cluster $CLUSTER is up with $total demo pods"

token=$(new_token kind-smoke)
[ -n "$token" ] || fail "could not create an API token in the server pod"
dir=$(mktemp -d)
mkdir "$dir/demo"
printf 'owners:\n  - kind-smoke\n' >"$dir/demo/owners.yaml"
# set_all VALUE: give demo/greeting this value on every pod at once, and wait until every pod serves it.
set_all() {
  printf 'schema:\n  type: string\nvalue: "%s"\n' "$1" >"$dir/demo/greeting.yaml"
  flagpole apply -server "$SERVER" -immediate "$dir" >/dev/null || fail "flagpole apply was refused"
  local start
  start=$(date +%s)
  until [ "$(serving "$1")" = "$total" ]; do
    [ $(($(date +%s) - start)) -lt 45 ] || fail "45s after the change only $(serving "$1") of $total pods serve $1"
    sleep 1
  done
}
good="good-$(date +%s)"
set_all "$good"
echo "   all $total pods serve $good"

# agent_status POD: the /status of the agent in POD, as JSON.
agent_status() {
  $K get --raw "/api/v1/namespaces/flagpole/pods/$1:8081/proxy/status"
}
# snapshot_holds VALUE: does the snapshot of demo in the object store hold VALUE?
# Read the way an agent reads it: a plain GET, here through the API server's proxy.
snapshot_holds() {
  local minio
  minio=$($K get pods -l app=minio -o jsonpath='{.items[0].metadata.name}')
  $K get --raw "/api/v1/namespaces/flagpole/pods/$minio:9000/proxy/flagpole/demo.json.gz" 2>/dev/null | gunzip 2>/dev/null | grep -q "$1"
}

# server_up: start the server again and wait until it answers on this machine.
# The Deployment is "ready" a moment before its published port passes requests on.
server_up() {
  $K scale deployment/server --replicas=1 >/dev/null
  $K rollout status deployment/server --timeout=120s >/dev/null
  local start
  start=$(date +%s)
  until curl -fsS -m 3 "$SERVER/v1/fleet" >/dev/null 2>&1; do
    [ $(($(date +%s) - start)) -lt 30 ] || fail "the server does not answer at $SERVER 30s after it became ready"
    sleep 1
  done
}

echo "1. Backend down: every service still reads its configs"
before=$(restarts)
$K scale deployment/server deployment/minio --replicas=0 >/dev/null
$K wait --for=delete pod -l 'app in (server, minio)' --timeout=60s >/dev/null
curl -fsS -m 3 "$SERVER/v1/fleet" >/dev/null 2>&1 && fail "the server still answers after being scaled to zero"
echo "   server and object store scaled to zero"
down_since=$(date +%s)
rounds=0
# Three poll intervals: every agent has had its polls refused more than once.
while [ $(($(date +%s) - down_since)) -lt 30 ]; do
  [ "$(serving "$good")" = "$total" ] || fail "with the backend down for $(($(date +%s) - down_since))s only $(serving "$good") of $total pods serve $good"
  rounds=$((rounds + 1))
  sleep 3
done
echo "   over 30s, $rounds rounds of asking all $total pods: every answer was $good"
for pod in $pods; do
  status=$(agent_status "$pod")
  grep -q '"ready":true' <<<"$status" || fail "the agent in $pod is not ready with the backend down: $status"
  grep -q '"last_error":""' <<<"$status" && fail "the agent in $pod reports no failed poll, so the backend was not down for it: $status"
done
echo "   all $total agents report a failed poll and are still ready"
[ "$(restarts)" = "$before" ] || fail "a container restarted:"$'\n'"$(restarts)"
echo "   no container restarted"

echo "2. Agent killed: its service does not fail, and it recovers from its own file"
victim=${go_pods%% *}
# The agent's process ID on the node, from the container runtime. Killing it
# there is a crash: the agent gets no signal it could handle.
cid=$($K get pod "$victim" -o jsonpath='{.status.initContainerStatuses[0].containerID}')
node="$CLUSTER-control-plane"
pid=$(docker exec "$node" crictl inspect --output go-template --template '{{.info.pid}}' "${cid#containerd://}")
agent_restarts() {
  $K get pod "$victim" -o jsonpath='{.status.initContainerStatuses[0].restartCount} {.status.initContainerStatuses[0].started}'
}
# On a new cluster an agent may already have been restarted once: its startup
# probe gives up after 60s, and the server can take longer than that to come up.
was=$(agent_restarts)
want="$((${was%% *} + 1)) true"
docker exec "$node" kill -9 "$pid"
echo "   sent SIGKILL to the agent in $victim"
asked=0
start=$(date +%s)
# Ask the service for at least 15s, and for as long as the agent is not back.
until [ $(($(date +%s) - start)) -ge 15 ] && [ "$(agent_restarts)" = "$want" ]; do
  got=$(ask "$victim" /) || fail "the service in $victim did not answer while its agent was down"
  [ "$got" = "$good" ] || fail "the service in $victim answered '$got' while its agent was down, want $good"
  asked=$((asked + 1))
  [ $(($(date +%s) - start)) -lt 90 ] || fail "90s after the kill the agent in $victim is not back: restarts and started = '$(agent_restarts)', want '$want'"
done
echo "   asked the service in $victim $asked times over $(($(date +%s) - start))s: every answer was $good"
$K logs "$victim" -c agent | grep '"msg":"ready"' | grep -q '"from":"local file"' ||
  fail "the restarted agent in $victim did not log that it became ready from its local file"
echo "   Kubernetes restarted the agent once; it became ready from its local file, with the server and the object store still down"
[ "$(restarts | grep -v "^$victim ")" = "$(grep -v "^$victim " <<<"$before")" ] || fail "a container in another pod restarted:"$'\n'"$(restarts)"
[ "$(restarts | grep "^$victim " | sed 's/.* demo=//')" = "$(grep "^$victim " <<<"$before" | sed 's/.* demo=//')" ] || fail "the service container in $victim restarted"
echo "   the service container did not restart, and nothing restarted in the other pods"

echo "3. New pod with the server down: it starts from the snapshot"
$K scale deployment/minio --replicas=1 >/dev/null
$K rollout status deployment/minio --timeout=120s >/dev/null
server_up
start=$(date +%s)
# The object store came back empty (its data is in the pod); the server
# writes every snapshot again within one interval.
until snapshot_holds "$good"; do
  [ $(($(date +%s) - start)) -lt 90 ] || fail "no snapshot of demo holds $good 90s after the backend came back"
  sleep 1
done
echo "   backend back; the snapshot of demo holds $good"
$K scale deployment/server --replicas=0 >/dev/null
$K wait --for=delete pod -l app=server --timeout=60s >/dev/null
curl -fsS -m 3 "$SERVER/v1/fleet" >/dev/null 2>&1 && fail "the server still answers after being scaled to zero"
echo "   server scaled to zero"
# Delete a pod other than the one whose agent was killed; the Deployment
# replaces it with a new one, whose file is empty.
gone=${go_pods##* }
$K delete pod "$gone" --wait=false >/dev/null
new=""
start=$(date +%s)
until [ -n "$new" ] && [ "$($K get pod "$new" -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}')" = "True" ]; do
  [ $(($(date +%s) - start)) -lt 90 ] || fail "no new demo pod became Ready within 90s with the server down"
  sleep 1
  for p in $($K get pods -l app=demo -o jsonpath='{.items[*].metadata.name}'); do
    case " $go_pods " in *" $p "*) ;; *) new=$p ;; esac
  done
done
$K logs "$new" -c agent | grep '"msg":"ready"' | grep -q '"from":"snapshot"' ||
  fail "the agent in the new pod $new did not log that it became ready from the snapshot"
[ "$(ask "$new" /)" = "$good" ] || fail "new pod $new serves '$(ask "$new" /)', want $good"
echo "   new pod $new became Ready within $(($(date +%s) - start))s; its agent became ready from the snapshot and it serves $good"
server_up
pods=$($K get pods -l 'app in (demo, demo-node)' -o jsonpath='{.items[*].metadata.name}')
set_all "$good-after"
echo "   server back; all $total pods, $victim and $new among them, serve a new value, $good-after"

echo "4. Bad config: the staged rollout stops and rolls back"
"$(dirname "$0")/kind-smoke-badconfig.sh" | sed 's/^/   /'

echo "PASS: all four failure tests"
