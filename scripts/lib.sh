# Shared by the scripts in this folder; they source it. It says which kind
# cluster they talk to and gives them a few small helpers.
#
# The defaults are the cluster `make kind-up` creates. The failure tests and
# the benchmarks create their own cluster beside it, under another name and
# on other ports, by setting these three variables.
CLUSTER=${CLUSTER:-flagpole}
K="kubectl --context kind-$CLUSTER -n flagpole"
SERVER=http://127.0.0.1:${SERVER_PORT:-18080} # ports from kind/cluster.yaml
PAGE=http://127.0.0.1:${PAGE_PORT:-13000}

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

# ask POD PATH: one request to a demo pod, through the API server's proxy.
ask() {
  $K get --raw "/api/v1/namespaces/flagpole/pods/$1:8000/proxy$2"
}

# serving VALUE: how many of the pods in $pods answer / with VALUE.
serving() {
  local n=0
  for pod in $pods; do
    if [ "$(ask "$pod" / 2>/dev/null)" = "$1" ]; then n=$((n + 1)); fi
  done
  echo "$n"
}

# One line per Go and Node demo pod: its name and how often its two containers restarted.
restarts() {
  $K get pods -l 'app in (demo, demo-node)' -o jsonpath='{range .items[*]}{.metadata.name} agent={.status.initContainerStatuses[0].restartCount} demo={.status.containerStatuses[0].restartCount}{"\n"}{end}'
}

# new_token PERSON: an API token for PERSON, made by the server binary inside
# its own pod. Callers keep it in a variable and never print it.
new_token() {
  $K exec deploy/server -- /app -new-token "$1" 2>/dev/null
}

# flagpole ARGS...: the command-line tool, as the person whose token is in $token.
flagpole() {
  FLAGPOLE_TOKEN=$token go run ./cmd/flagpole "$@"
}
