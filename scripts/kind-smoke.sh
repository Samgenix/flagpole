#!/usr/bin/env bash
# Smoke test for the kind cluster started by `make kind-up`:
#   1. a demo pod's container does not start while its agent is not ready;
#   2. a config change applied by an owner reaches every demo pod, with no
#      container restarting, and the same change by a non-owner is refused;
#   3. the status page lists every pod at the new version, and the flag at
#      the rollout just applied;
#   4. the Go and the Node demo services give each user the same flag answer
#      and the same experiment variant;
#   5. users assigned to an experiment variant by several pods are each
#      stored once, and the status page shows the stored counts;
#   6. a staged change reaches only the pods in its first stage, and a
#      rollback returns every pod to the value from before;
#   7. a write through the portal's own routes is refused without a token;
#      with an owner's token an emergency override reaches every pod, is in
#      the audit log under that person's name, and the next apply ends it;
#   8. with the server scaled to zero, a new demo pod still starts from the
#      snapshot and serves the new value.
# Exits non-zero at the first check that fails.
#
# MODE=push runs the same checks with every agent started with -stream, and
# three more: each pod holds a stream open, a change arrives in a few seconds
# and not within one poll, and the streams come back after the server was
# gone. The cluster is put back in pull mode at the end.
set -euo pipefail

. "$(dirname "$0")/lib.sh"
MODE=${MODE:-pull}
[ "$MODE" = pull ] || [ "$MODE" = push ] || fail "MODE=$MODE; want pull or push"

# How many demo pods there should be, Go and Node together.
demo_pods() {
  $K get deployment demo demo-node -o jsonpath='{range .items[*]}{.spec.replicas}{"\n"}{end}' | paste -sd+ - | bc
}

# How many streams the server holds open.
streams() {
  curl -fsS "$SERVER/metrics" | sed -n 's/^flagpole_streams_open //p'
}

# One line per Go demo pod (this script restarts none of them): its name and how often its two containers restarted.
restarts() {
  $K get pods -l app=demo -o jsonpath='{range .items[*]}{.metadata.name} agent={.status.initContainerStatuses[0].restartCount} demo={.status.containerStatuses[0].restartCount}{"\n"}{end}'
}

# The demo Deployment again, as one pod whose agent is pointed at a server
# and a snapshot store that do not exist. Its agent has nothing to fill its
# file from, so it never becomes ready.
$K delete deployment demo-blocked --ignore-not-found >/dev/null
# Whatever happens below, leave the cluster as it was found.
cleanup() {
  $K delete deployment demo-blocked --ignore-not-found --wait=false >/dev/null
  $K scale deployment/server --replicas=1 >/dev/null
  if [ "$MODE" = push ]; then
    # The manifests say pull; applying them again takes -stream off.
    $K apply -f k8s/demo.yaml -f k8s/demo-node.yaml >/dev/null
    $K rollout status deployment/demo deployment/demo-node --timeout=300s >/dev/null
    echo "   agents back in pull mode"
  fi
  rm -rf "${dir:-}"
}
trap cleanup EXIT
if [ "$MODE" = push ]; then
  echo "0. Every agent is restarted with -stream"
  for d in demo demo-node; do
    $K patch deployment "$d" --type=json -p '[{"op":"add","path":"/spec/template/spec/initContainers/0/args/-","value":"-stream"}]' >/dev/null
  done
  $K rollout status deployment/demo deployment/demo-node --timeout=300s >/dev/null
  want=$(demo_pods)
  start=$(date +%s)
  until [ "$(streams)" = "$want" ]; do
    [ $(($(date +%s) - start)) -lt 60 ] || fail "the server holds $(streams) streams open, want one for each of the $want demo pods"
    sleep 1
  done
  echo "   the server holds $want streams open, one for each demo pod"
fi
echo "1. The demo container waits for its agent"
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
if FLAGPOLE_TOKEN=$stranger go run ./cmd/flagpole apply -server "$SERVER" -immediate "$dir" >/dev/null 2>&1; then
  fail "a person who is not an owner of demo was allowed to change it"
fi
echo "   a change by a non-owner was refused"

# A rollout left behind by an interrupted run would make the server refuse
# the change below; undo it. With nothing rolling out this fails, quietly.
FLAGPOLE_TOKEN=$token go run ./cmd/flagpole rollback -server "$SERVER" demo greeting >/dev/null 2>&1 || true
# -immediate: to every pod at once. Step 5 applies a change in stages.
reply=$(FLAGPOLE_TOKEN=$token go run ./cmd/flagpole apply -server "$SERVER" -immediate "$dir") ||
  fail "flagpole apply was refused (is demo owned by someone other than kind-smoke?)"
seq=$(sed -nE 's/.*greeting is now version ([0-9]+).*/\1/p' <<<"$reply")
[ -n "$seq" ] || fail "apply did not report a new version: $reply"
echo "   applied demo/greeting = $greeting as version $seq"
# The same apply may also have written the flag and the experiment, as later
# versions. A pod that has everything holds the highest version this apply made.
newest=$(sed -nE 's/.* is now version ([0-9]+).*/\1/p' <<<"$reply" | sort -n | tail -1)

# Ask each pod directly, through the Kubernetes API server's proxy to that pod.
# In pull mode a pod has the change within a poll (10 seconds) and a cache
# window; in push mode it must not take a poll. Either way the demo's client
# library then needs up to a second to notice that the file changed.
limit=30
[ "$MODE" = pull ] || limit=5
start=$(date +%s)
for pod in $pods; do
  until [ "$($K get --raw "/api/v1/namespaces/flagpole/pods/$pod:8000/proxy/")" = "$greeting" ]; do
    [ $(($(date +%s) - start)) -lt $limit ] || fail "$pod does not serve $greeting ${limit}s after the change ($MODE mode)"
    sleep 1
  done
  echo "   $pod serves $greeting"
done
echo "   all $count pods within $(($(date +%s) - start))s of the write"

[ "$(restarts)" = "$before" ] || fail "a container restarted during the change:"$'\n'"$(restarts)"
echo "   no container restarted"

echo "3. The status page lists every pod at version $newest"
curl -fsS "$PAGE" | grep -q "flagpole portal" || fail "the portal at $PAGE does not load"
# The Node pods too: step 4 compares their answers with a Go pod's, which
# only means something once both hold the same version of the flag.
node_pods=$($K get pods -l app=demo-node -o jsonpath='{.items[*].metadata.name}')
[ -n "$node_pods" ] || fail "found no Node demo pods; run 'make kind-up' first"
for pod in $pods $node_pods; do
  want="\"pod\":\"$pod\",\"tenants\":\[\"demo\"\],\"cursor\":$newest,\"last_seen\":\"[^\"]*\",\"stale\":false"
  until curl -fsS "$PAGE/api/fleet" | grep -q "$want"; do
    [ $(($(date +%s) - start)) -lt 45 ] || fail "the status page does not show $pod at version $newest"
    sleep 1
  done
done
nodes=$(wc -w <<<"$node_pods" | tr -d ' ')
echo "   $((count + nodes)) of $((count + nodes)) pods listed at version $newest, none stale"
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
go_pod=${pods%% *}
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
echo "   flag new_checkout at $rollout%: 1 Go pod and $nodes Node pods agree on all $users users ($on on, $((users - on)) off)"
echo "   experiment button_color at 50/50: they agree on all $users users ($blue blue, $((users - blue)) green)"

echo "5. Each user assigned to a variant is stored once"
# Ten users no earlier run has used. Each is asked for on one Go pod and on
# every Node pod, so each is reported more than once.
stamp=$(date +%s)
asked=0
for i in $(seq 10); do
  for pod in $go_pod $node_pods; do
    [ "$(ask "$pod" "/variant?user=smoke-$stamp-$i")" != "none" ] || fail "$pod assigned no variant to smoke-$stamp-$i"
    asked=$((asked + 1))
  done
done
# The table is read the way an analysis tool would read it: with SQL.
sql() {
  $K exec deploy/postgres -- psql -U flagpole -d flagpole -tAc "$1"
}
stored() {
  sql "SELECT count(*) FROM exposures WHERE experiment = 'demo/button_color' AND unit_id LIKE 'smoke-$stamp-%'"
}
start=$(date +%s)
until [ "$(stored)" = 10 ]; do
  [ $(($(date +%s) - start)) -lt 30 ] || fail "$(stored) of the 10 users are stored 30s after $asked assignments"
  sleep 1
done
sleep 3 # time for a repeat to be stored, if one could be
[ "$(stored)" = 10 ] || fail "$(stored) rows for 10 users: a repeat was stored"
echo "   $asked assignments of 10 new users on $((nodes + 1)) pods: 10 rows stored"
# The status page shows the same numbers as the table holds.
want=$(sql "SELECT count(*) FROM exposures")
shown() {
  curl -fsS "$PAGE/api/exposures" | grep -o '"units":[0-9]*' | cut -d: -f2 | paste -sd+ - | bc
}
[ "$(shown)" = "$want" ] || fail "the status page counts $(shown) users, the table holds $want"
echo "   the status page counts $want users over all variants, as the table does"

echo "6. A staged change reaches the first pods only, and a rollback takes it back"
staged="$greeting-staged"
printf 'schema:\n  type: string\nvalue: %s\n' "$staged" >"$dir/demo/greeting.yaml"
reply=$(FLAGPOLE_TOKEN=$token go run ./cmd/flagpole apply -server "$SERVER" "$dir") || fail "the staged apply was refused"
grep -q "going to 1% of pods first" <<<"$reply" || fail "the change did not start a rollout: $reply"
# Hold it at the first stage while the pods are counted.
FLAGPOLE_TOKEN=$token go run ./cmd/flagpole pause -server "$SERVER" demo greeting >/dev/null || fail "could not pause the rollout"
all_pods="$pods $node_pods"
total=$(wc -w <<<"$all_pods" | tr -d ' ')
# serving VALUE: how many of the Go and Node demo pods answer / with VALUE.
serving() {
  local n=0
  for pod in $all_pods; do
    [ "$(ask "$pod" /)" = "$1" ] && n=$((n + 1))
  done
  echo "$n"
}
# The server's own count of pods that have reported holding the new version.
holding() {
  curl -fsS "$SERVER/v1/rollouts" | sed -nE 's/^\{"rollouts":\[\{[^}]*"key":"greeting"[^}]*"holding":([0-9]+)\}.*/\1/p'
}
start=$(date +%s)
until [ "$(holding)" -ge 1 ] 2>/dev/null && [ "$(serving "$staged")" = "$(holding)" ]; do
  [ $(($(date +%s) - start)) -lt 30 ] || fail "30s after the staged apply, $(serving "$staged") pods serve $staged and the server counts '$(holding)'"
  sleep 1
done
new=$(serving "$staged")
old=$(serving "$greeting")
[ "$new" -lt "$total" ] && [ $((new + old)) -eq "$total" ] ||
  fail "at the first stage $new of $total pods serve the new value and $old the old one; want some but not all on the new one, and the rest on the old one"
echo "   at 1%, widened to reach one pod: $new of $total pods serve $staged, the other $old still serve $greeting"

FLAGPOLE_TOKEN=$token go run ./cmd/flagpole rollback -server "$SERVER" demo greeting >/dev/null || fail "the rollback was refused"
start=$(date +%s)
until [ "$(serving "$greeting")" = "$total" ]; do
  [ $(($(date +%s) - start)) -lt 30 ] || fail "30s after the rollback only $(serving "$greeting") of $total pods serve $greeting"
  sleep 1
done
echo "   after the rollback all $total pods serve $greeting again, within $(($(date +%s) - start))s"

echo "7. The portal's writes need a token and are written to the audit log"
# These are the requests the page in the browser makes: to the web app's own
# routes, which pass them to the server with the token.
override="override-$(date +%s)"
body="{\"value\":\"$override\",\"reason\":\"kind-smoke $override\"}"
write="$PAGE/api/tenants/demo/configs/greeting/override"
reply=$(curl -sS -w '%{http_code}' -X POST -d "$body" "$write" | tr '\n' ' ')
[ "$reply" = "missing or invalid token 401" ] || fail "an override without a token answered '$reply', want the server's refusal and 401"
[ "$(curl -sS -o /dev/null -w '%{http_code}' "$PAGE/api/audit")" = 401 ] || fail "the page gave the audit log to a request without a token"
[ "$(serving "$override")" = 0 ] || fail "the refused override reached a pod"
echo "   without a token the override and the audit log are refused: missing or invalid token"

# The token goes in a header from a file descriptor, so it is in no command line.
curl -fsS -o /dev/null -X POST -H @<(echo "Authorization: Bearer $token") -d "$body" "$write" || fail "the override with an owner's token was refused"
start=$(date +%s)
until [ "$(serving "$override")" = "$total" ]; do
  [ $(($(date +%s) - start)) -lt 30 ] || fail "30s after the override only $(serving "$override") of $total pods serve $override"
  sleep 1
done
curl -fsS "$PAGE/api/configs" | grep -Eq "\"key\":\"greeting\"[^}]*\}[^}]*\"override\":\"kind-smoke $override\"" ||
  fail "the page's config list does not mark demo/greeting as overridden"
curl -fsS -H @<(echo "Authorization: Bearer $token") "$PAGE/api/audit" |
  grep -Eq "\"person\":\"kind-smoke\",\"tenant\":\"demo\",\"path\":\"override\",\"outcome\":\"accepted\",\"detail\":\"[^\"]*kind-smoke $override" ||
  fail "the audit log has no accepted override by kind-smoke with its reason"
echo "   with the owner's token all $total pods serve $override within $(($(date +%s) - start))s; the page marks the config overridden and the audit log names kind-smoke"

# Git still says $greeting: the next apply puts it back and ends the override.
printf 'schema:\n  type: string\nvalue: %s\n' "$greeting" >"$dir/demo/greeting.yaml"
FLAGPOLE_TOKEN=$token go run ./cmd/flagpole apply -server "$SERVER" -immediate "$dir" >/dev/null || fail "the apply after the override was refused"
start=$(date +%s)
until [ "$(serving "$greeting")" = "$total" ]; do
  [ $(($(date +%s) - start)) -lt 30 ] || fail "30s after the apply only $(serving "$greeting") of $total pods serve $greeting"
  sleep 1
done
curl -fsS "$PAGE/api/configs" | grep -Eq "\"key\":\"greeting\"[^}]*\}[^}]*\"override\":\"\"" ||
  fail "demo/greeting is still marked as overridden after the next apply"
echo "   after the next apply all $total pods serve $greeting again and the mark is gone"

echo "8. A new pod starts while the server is down"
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
if [ "$MODE" = push ]; then
  # Every stream ended when the server went away. Each agent tries again
  # about every poll interval, and has been polling in the meantime.
  want=$(demo_pods)
  start=$(date +%s)
  until [ "$(streams 2>/dev/null)" = "$want" ]; do
    [ $(($(date +%s) - start)) -lt 60 ] || fail "60s after the server returned it holds '$(streams)' streams open, want $want"
    sleep 1
  done
  echo "   all $want agents opened their stream again within $(($(date +%s) - start))s"
fi

echo "PASS"
