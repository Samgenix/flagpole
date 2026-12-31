.PHONY: test validate up down run kind-up kind-smoke kind-smoke-push kind-smoke-badconfig kind-down failure-tests bench

# Pass a POSTGRES_PASSWORD override from .env to the Go commands, as Compose does.
-include .env
export

# -count=1: always run, because the tests' input is a database, not only files.
# Then the TypeScript client: a type check and its tests (Node 24 or newer).
# The agent and rollout tests run twice: as written (agents that poll), and
# again with every agent they start in push mode (-stream).
test: up
	go test -count=1 -race ./...
	FLAGPOLE_TEST_STREAM=1 go test -count=1 -race ./internal/agent ./internal/control
	cd client-ts && { [ -d node_modules ] || npm ci; } && npm test

# Check the example config files, as CI does.
validate:
	go run ./cmd/flagpole validate configs

up:
	docker compose up -d --wait

down:
	docker compose down

run: up
	go run ./cmd/server

# Which kind cluster, and the two ports it publishes on 127.0.0.1. The
# failure tests and the benchmarks pass other values, so their cluster can
# run beside this one.
CLUSTER ?= flagpole
SERVER_PORT ?= 18080
PAGE_PORT ?= 13000
# Every kubectl call names the context, so it can only ever touch this cluster.
K = kubectl --context kind-$(CLUSTER) -n flagpole

# Create the kind cluster if it is missing, build the five images, copy them
# into the cluster and start everything. Safe to run again after a code change.
kind-up:
	kind get clusters | grep -qx $(CLUSTER) || sed -e 's/18080/$(SERVER_PORT)/' -e 's/13000/$(PAGE_PORT)/' kind/cluster.yaml | kind create cluster --name $(CLUSTER) --config -
	docker build -t flagpole-server:dev --build-arg CMD=server .
	docker build -t flagpole-agent:dev --build-arg CMD=agent .
	docker build -t flagpole-demo:dev --build-arg CMD=demo .
	docker build -t flagpole-demo-node:dev client-ts
	docker build -t flagpole-web:dev web
	kind load docker-image --name $(CLUSTER) flagpole-server:dev flagpole-agent:dev flagpole-demo:dev flagpole-demo-node:dev flagpole-web:dev
	# The image tag never changes, so pods that were already running must be
	# restarted to pick up rebuilt images. On a new cluster there are none.
	@if $(K) get deployment/demo >/dev/null 2>&1; then running=yes; fi; \
	kubectl --context kind-$(CLUSTER) apply -f k8s/ && \
	if [ -n "$$running" ]; then $(K) rollout restart deployment/server deployment/web deployment/demo deployment/demo-node; fi
	for d in postgres minio kafka server web demo demo-node; do $(K) rollout status deployment/$$d --timeout=300s || exit 1; done
	@echo "server: http://127.0.0.1:$(SERVER_PORT)   portal: http://127.0.0.1:$(PAGE_PORT)"

kind-smoke:
	./scripts/kind-smoke.sh

# The same checks with every agent in push mode (-stream), and three more
# about the stream itself. Leaves the cluster in pull mode.
kind-smoke-push:
	MODE=push ./scripts/kind-smoke.sh

# The health gate: a healthy change finishes by itself, a bad one is rolled back.
kind-smoke-badconfig:
	./scripts/kind-smoke-badconfig.sh

# The failure tests, on a cluster of their own that the script creates and
# deletes: backend down, agent killed, new pod with the server down, bad config.
failure-tests:
	CLUSTER=flagpole-failure SERVER_PORT=28080 PAGE_PORT=23000 ./scripts/failure-tests.sh

# The benchmarks behind the numbers in the README; about an hour and a quarter.
# Results and charts are written to bench/results/.
bench:
	CLUSTER=flagpole-bench SERVER_PORT=28081 PAGE_PORT=23001 ./scripts/bench.sh

kind-down:
	kind delete cluster --name $(CLUSTER)
