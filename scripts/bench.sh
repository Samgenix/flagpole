#!/usr/bin/env bash
# The five benchmarks, one after the other, about two and a half hours in all:
#   1. database queries per poll, against the Postgres from `make up`;
#   2. propagation time at growing fleet sizes, on a kind cluster this script
#      creates and deletes (named flagpole-bench, on its own ports);
#   3. pod start time with and without the snapshot, on the same cluster;
#   4. propagation time again in pull mode and in push mode, with what each
#      costs the server, on the same cluster;
#   5. the agent's two local stores, SQLite and Pebble, on this machine's disk.
# Raw results go to bench/results/*.json, and a chart is drawn beside each.
# What each one measures, and how, is in the "method" field of its JSON file.
set -euo pipefail

# Exported, so that the `make kind-up` below builds this cluster.
export CLUSTER=${CLUSTER:-flagpole-bench} SERVER_PORT=${SERVER_PORT:-28081} PAGE_PORT=${PAGE_PORT:-23001}
. "$(dirname "$0")/lib.sh"
[ "$CLUSTER" != flagpole ] || fail "refusing to run on the cluster named flagpole: this script deletes its cluster"

echo "1. Database queries per poll"
make up
go run ./bench queries

echo "2. Propagation time"
kind delete cluster --name "$CLUSTER" >/dev/null 2>&1
trap 'kind delete cluster --name "$CLUSTER" >/dev/null 2>&1 || true' EXIT
make kind-up >/dev/null
go run ./bench propagation -cluster "$CLUSTER" -server "$SERVER"

echo "3. Pod start time"
go run ./bench startup -cluster "$CLUSTER" -server "$SERVER"

echo "4. Push against pull"
go run ./bench propagation -cluster "$CLUSTER" -server "$SERVER" -sizes 5,10,25 -modes pull,push -costs -every 10ms -out push-vs-pull.json

# After the cluster is gone, so nothing else of this script is using the disk.
kind delete cluster --name "$CLUSTER" >/dev/null 2>&1 || true
echo "5. Local stores"
go run ./bench stores

go run ./bench plot
echo "Results and charts are in bench/results/"
