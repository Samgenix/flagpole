#!/usr/bin/env bash
# Smoke test for the kind cluster started by `make kind-up`:
#   1. a demo pod's container does not start while its agent is not ready;
#   2. a config change applied by an owner reaches every demo pod, with no
#      container restarting, and the same change by a non-owner is refused;
#   3. the status page lists every pod at the new version, and the flag at
#      the rollout just applied;
#   4. the Go and the Node demo services give each user the same flag answer
#      and the same experiment variant;
#   5. with the server scaled to zero, a new demo pod still starts from the
#      snapshot and serves the new value.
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
# and a snapshot store that do not exist. Its agent has nothing to fill its
# file from, so it never becomes ready.
$K delete deployment demo-blocked --ignore-not-found >/dev/null
# Whatever happens below, leave the cluster as it was found.
cleanup() {
  $K delete deployment demo-blocked --ignore-not-found --wait=false >/dev/null
  $K scale deployment/server --replicas=1 >/dev/null
  rm -rf "${dir:-}"
}
trap cleanup EXIT
sed -e 's/name: demo$/name: demo-blocked/' \
  -e 's/app: demo }/app: demo-blocked }/' \
  -e 's/replicas: 5/replicas: 1/' \
  -e 's#http://server:8080#http://no-such-server:8080#' \
  -e 's#http://minio:9000#http://no-such-store:9000#' \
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
echo "   10s after its agent started with no server and no snapshot to load, the demo container is still waiting (PodInitializing)"
$K delete deployment demo-blocked --wait=false >/dev/null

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
# A flag and an experiment for steps 3 and 4. The rollout is somewhere from 40
# to 60, picked from the clock, so that most runs change the flag and step 3
# sees the status page follow. Everyone in NG gets the flag.
rollout=$((40 + $(date +%s) % 21))
printf 'schema:\n  type: flag\nvalue:\n  rollout: %s\n  rules:\n    - attribute: country\n      in: [NG]\n      on: true\n' "$rollout" >"$dir/demo/new_checkout.yaml"
printf 'schema:\n  type: experiment\nvalue:\n  variants:\n    - name: blue\n      weight: 50\n    - name: green\n      weight: 50\n' >"$dir/demo/button_color.yaml"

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
# The same apply may also have written the flag and the experiment, as later
# versions. A pod that has everything holds the highest version this apply made.
newest=$(sed -nE 's/.* is now version ([0-9]+).*/\1/p' <<<"$reply" | sort -n | tail -1)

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

echo "3. The status page lists every pod at version $newest"
curl -fsS "$PAGE" | grep -q "flagpole status" || fail "the status page at $PAGE does not load"
for pod in $pods; do
  want="\"pod\":\"$pod\",\"tenants\":\[\"demo\"\],\"cursor\":$newest,\"last_seen\":\"[^\"]*\",\"stale\":false"
  until curl -fsS "$PAGE/api/fleet" | grep -q "$want"; do
    [ $(($(date +%s) - start)) -lt 45 ] || fail "the status page does not show $pod at version $newest"
    sleep 1
  done
done
echo "   $count of $count pods listed at version $newest, none stale"
# The flag is the last row of the list (sorted by name, after button_color),
# so the rollout that follows its name on the line is its own.
until curl -fsS "$PAGE/api/flags" | grep -Eq "\"key\":\"new_checkout\".*\"rollout\":$rollout[,}]"; do
  [ $(($(date +%s) - start)) -lt 45 ] || fail "the status page does not show new_checkout at $rollout%"
  sleep 1
done
curl -fsS "$PAGE/api/flags" | grep -q '"key":"button_color","schema":{"type":"experiment"}' ||
  fail "the status page does not list the experiment button_color"
echo "   flag new_checkout listed at $rollout%, experiment button_color listed"

echo "4. Go and Node give each user the same answer"
# ask POD PATH: one request to a demo pod, through the API server's proxy.
ask() {
  $K get --raw "/api/v1/namespaces/flagpole/pods/$1:8000/proxy$2"
}
go_pod=${pods%% *}
node_pods=$($K get pods -l app=demo-node -o jsonpath='{.items[*].metadata.name}')
[ -n "$node_pods" ] || fail "found no Node demo pods; run 'make kind-up' first"
# Every pod has the flag once it answers "on" for a user in NG (the rule says
# so whatever the user's bucket; without the flag the answer is "off"), and
# the experiment once it names a variant.
for pod in $go_pod $node_pods; do
  until [ "$(ask "$pod" "/flag?user=probe&country=NG")" = "on" ] && [ "$(ask "$pod" "/variant?user=probe")" != "none" ]; do
    [ $(($(date +%s) - start)) -lt 60 ] || fail "$pod does not have the flag and the experiment 60s after the change"
    sleep 1
  done
done
users=20
on=0
blue=0
for i in $(seq $users); do
  for path in "/flag?user=user-$i" "/variant?user=user-$i"; do
    want=$(ask "$go_pod" "$path")
    for pod in $node_pods; do
      got=$(ask "$pod" "$path")
      [ "$got" = "$want" ] || fail "$path: Go pod $go_pod says $want, Node pod $pod says $got"
    done
    case $want in on) on=$((on + 1)) ;; blue) blue=$((blue + 1)) ;; esac
  done
done
# If every user got the same answer, agreeing would prove nothing.
[ "$on" -gt 0 ] && [ "$on" -lt "$users" ] || fail "at $rollout%, $on of $users users are on; want some on and some off"
[ "$blue" -gt 0 ] && [ "$blue" -lt "$users" ] || fail "at 50/50, $blue of $users users are blue; want some blue and some green"
nodes=$(wc -w <<<"$node_pods" | tr -d ' ')
echo "   flag new_checkout at $rollout%: 1 Go pod and $nodes Node pods agree on all $users users ($on on, $((users - on)) off)"
echo "   experiment button_color at 50/50: they agree on all $users users ($blue blue, $((users - blue)) green)"

echo "5. A new pod starts while the server is down"
# The snapshot is read the way an agent reads it: a plain GET, here through
# the API server's proxy to the MinIO pod. grep -a: the file is gzip, read as text after gunzip.
minio=$($K get pods -l app=minio -o jsonpath='{.items[0].metadata.name}')
until $K get --raw "/api/v1/namespaces/flagpole/pods/$minio:9000/proxy/flagpole/demo.json.gz" 2>/dev/null | gunzip 2>/dev/null | grep -q "$greeting"; do
  [ $(($(date +%s) - start)) -lt 90 ] || fail "no snapshot of demo holds $greeting 90s after the change"
  sleep 1
done
echo "   the snapshot of demo holds $greeting"

$K scale deployment/server --replicas=0 >/dev/null
$K wait --for=delete pod -l app=server --timeout=60s >/dev/null
curl -fsS -m 3 "$SERVER/v1/fleet" >/dev/null 2>&1 && fail "the server still answers after being scaled to zero"
echo "   server scaled to zero"

# Delete one demo pod; the Deployment replaces it with a new one, whose file is empty.
victim=${pods%% *}
$K delete pod "$victim" --wait=false >/dev/null
new=""
down_since=$(date +%s)
until [ -n "$new" ] && [ "$($K get pod "$new" -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}')" = "True" ]; do
  [ $(($(date +%s) - down_since)) -lt 90 ] || fail "no new demo pod became Ready within 90s with the server down"
  sleep 1
  # The new pod is the one whose name was not in the list taken before.
  for p in $($K get pods -l app=demo -o jsonpath='{.items[*].metadata.name}'); do
    case " $pods " in *" $p "*) ;; *) new=$p ;; esac
  done
done
got=$($K get --raw "/api/v1/namespaces/flagpole/pods/$new:8000/proxy/")
[ "$got" = "$greeting" ] || fail "new pod $new serves '$got', want $greeting"
echo "   new pod $new became Ready in $(($(date +%s) - down_since))s and serves $greeting"

$K scale deployment/server --replicas=1 >/dev/null
$K rollout status deployment/server --timeout=120s >/dev/null
echo "   server back"

echo "PASS"
