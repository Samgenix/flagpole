.PHONY: test validate up down run kind-up kind-smoke kind-smoke-badconfig kind-down

# Pass a POSTGRES_PASSWORD override from .env to the Go commands, as Compose does.
-include .env
export

# -count=1: always run, because the tests' input is a database, not only files.
# Then the TypeScript client: a type check and its tests (Node 24 or newer).
test: up
	go test -count=1 -race ./...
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

# Every kubectl call names the context, so it can only ever touch this cluster.
K = kubectl --context kind-flagpole -n flagpole

# Create the kind cluster if it is missing, build the five images, copy them
# into the cluster and start everything. Safe to run again after a code change.
kind-up:
	kind get clusters | grep -qx flagpole || kind create cluster --name flagpole --config kind/cluster.yaml
	docker build -t flagpole-server:dev --build-arg CMD=server .
	docker build -t flagpole-agent:dev --build-arg CMD=agent .
	docker build -t flagpole-demo:dev --build-arg CMD=demo .
	docker build -t flagpole-demo-node:dev client-ts
	docker build -t flagpole-web:dev web
	kind load docker-image --name flagpole flagpole-server:dev flagpole-agent:dev flagpole-demo:dev flagpole-demo-node:dev flagpole-web:dev
	# The image tag never changes, so pods that were already running must be
	# restarted to pick up rebuilt images. On a new cluster there are none.
	@if $(K) get deployment/demo >/dev/null 2>&1; then running=yes; fi; \
	kubectl --context kind-flagpole apply -f k8s/ && \
	if [ -n "$$running" ]; then $(K) rollout restart deployment/server deployment/web deployment/demo deployment/demo-node; fi
	for d in postgres minio kafka server web demo demo-node; do $(K) rollout status deployment/$$d --timeout=300s || exit 1; done
	@echo "server: http://127.0.0.1:18080   status page: http://127.0.0.1:13000"

kind-smoke:
	./scripts/kind-smoke.sh

# The health gate: a healthy change finishes by itself, a bad one is rolled back.
kind-smoke-badconfig:
	./scripts/kind-smoke-badconfig.sh

kind-down:
	kind delete cluster --name flagpole
