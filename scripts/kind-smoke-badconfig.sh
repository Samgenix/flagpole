#!/usr/bin/env bash
# The health gate on the kind cluster started by `make kind-up`, with nobody
# typing advance or rollback:
#   1. a healthy staged change moves through every stage by itself and
#      reaches every demo pod;
#   2. a bad config (an empty greeting: valid, but the demo service reports
#      unhealthy with it) stops at the first stage and is rolled back, and
#      every pod serves the good value again;
#   3. the status page shows the rollback, and no container restarted.
# Takes about three minutes: a stage needs three polls, 10 seconds apart.
# Exits non-zero at the first check that fails.
set -euo pipefail

. "$(dirname "$0")/lib.sh"

# field NAME: one field of the first rollout the server lists. That is the
# one in progress, or the one that ended last.
field() {
  curl -fsS "$SERVER/v1/rollouts" | sed -nE "s/^\{\"rollouts\":\[\{[^}]*\"$1\":\"?([^\",}]*)\"?[,}].*/\1/p"
}

pods=$($K get pods -l 'app in (demo, demo-node)' -o jsonpath='{.items[*].metadata.name}')
total=$(wc -w <<<"$pods" | tr -d ' ')
[ "$total" -ge 2 ] || fail "found $total demo pods; run 'make kind-up' first"

# A token for a person named kind-smoke, made by the server binary inside its
# own pod. It is kept in a variable and never printed.
token=$(new_token kind-smoke)
[ -n "$token" ] || fail "could not create an API token in the server pod"
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
mkdir "$dir/demo"
printf 'owners:\n  - kind-smoke\n' >"$dir/demo/owners.yaml"
# set_greeting VALUE: write the config file; the next apply sends it.
set_greeting() {
  printf 'schema:\n  type: string\nvalue: "%s"\n' "$1" >"$dir/demo/greeting.yaml"
}

echo "0. Start from a value every pod serves"
good="good-$(date +%s)" # a value no earlier run has written
# A rollout left behind by an interrupted run would make the server refuse
# the change; undo it. With nothing rolling out this fails, quietly.
flagpole rollback -server "$SERVER" demo greeting >/dev/null 2>&1 || true
set_greeting "$good"
flagpole apply -server "$SERVER" -immediate "$dir" >/dev/null || fail "flagpole apply was refused (is demo owned by someone other than kind-smoke?)"
start=$(date +%s)
until [ "$(serving "$good")" = "$total" ]; do
  [ $(($(date +%s) - start)) -lt 30 ] || fail "30s after the change only $(serving "$good") of $total pods serve $good"
  sleep 1
done
echo "   all $total pods serve $good"
before=$(restarts)

echo "1. A healthy change goes through every stage by itself"
better="$good-v2"
set_greeting "$better"
reply=$(flagpole apply -server "$SERVER" "$dir") || fail "the staged apply was refused"
seq=$(sed -nE 's/.*greeting is now version ([0-9]+).*/\1/p' <<<"$reply")
grep -q "going to 1% of pods first" <<<"$reply" || fail "the change did not start a rollout: $reply"
echo "   applied demo/greeting = $better as version $seq, and typed nothing more"
start=$(date +%s)
shown=""
until [ "$(field state)" = "done" ]; do
  [ "$(field seq)" = "$seq" ] || fail "the first rollout listed is version $(field seq), want $seq"
  [ "$(field state)" = "active" ] || fail "the rollout of a healthy change is $(field state): $(field detail)"
  # One line each time the stage or the number of pods with the value changes.
  now="at $(field percent)% of pods, $(serving "$better") of $total pods serve the new value"
  if [ "$now" != "$shown" ]; then
    echo "   $(($(date +%s) - start))s: $now"
    shown=$now
  fi
  [ $(($(date +%s) - start)) -lt 300 ] || fail "the rollout is not done after 300s; it is at $(field percent)%"
  sleep 2
done
echo "   $(($(date +%s) - start))s: done"
until [ "$(serving "$better")" = "$total" ]; do
  [ $(($(date +%s) - start)) -lt 330 ] || fail "the rollout is done but only $(serving "$better") of $total pods serve $better"
  sleep 1
done
echo "   all $total pods serve $better"

echo "2. A bad config stops at the first stage and is rolled back"
# An empty greeting passes validation (it is a string) and the demo service
# reports unhealthy with it: the kind of mistake a schema cannot catch.
set_greeting ""
reply=$(flagpole apply -server "$SERVER" "$dir") || fail "the staged apply of the bad config was refused"
seq=$(sed -nE 's/.*greeting is now version ([0-9]+).*/\1/p' <<<"$reply")
echo "   applied demo/greeting = \"\" as version $seq, and typed nothing more"
start=$(date +%s)
most=0 # the most pods seen serving the bad value at one time
until [ "$(field state)" = "rolled_back" ]; do
  [ "$(field seq)" = "$seq" ] || fail "the first rollout listed is version $(field seq), want $seq"
  [ "$(field percent)" = "1" ] || fail "the bad config got past the first stage, to $(field percent)%"
  bad=$(serving "")
  [ "$bad" -le "$most" ] || most=$bad
  [ $(($(date +%s) - start)) -lt 120 ] || fail "the bad config is not rolled back after 120s; the rollout is $(field state)"
  sleep 1
done
echo "   $(($(date +%s) - start))s: $(field detail)"
[ "$most" -ge 1 ] && [ "$most" -lt "$total" ] || fail "at most $most of $total pods served the bad value; want at least one and not all"
echo "   at most $most of $total pods ever served the bad value"
until [ "$(serving "$better")" = "$total" ]; do
  [ $(($(date +%s) - start)) -lt 150 ] || fail "after the rollback only $(serving "$better") of $total pods serve $better"
  sleep 1
done
echo "   $(($(date +%s) - start))s: all $total pods serve $better again"

echo "3. The status page shows it, and nothing restarted"
curl -fsS "$PAGE/api/rollouts" | grep -Eq "\"seq\":$seq,[^}]*\"state\":\"rolled_back\"[^}]*health gate" ||
  fail "the status page does not show version $seq as rolled back by the health gate"
echo "   $PAGE lists version $seq as rolled back by the health gate"
[ "$(restarts)" = "$before" ] || fail "a container restarted:"$'\n'"$(restarts)"
echo "   no container restarted"

echo "PASS"
