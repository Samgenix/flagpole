.PHONY: test up down run

# Pass a POSTGRES_PASSWORD override from .env to the Go commands, as Compose does.
-include .env
export

# -count=1: always run, because the tests' input is a database, not only files.
test: up
	go test -count=1 -race ./...

up:
	docker compose up -d --wait

down:
	docker compose down

run: up
	go run ./cmd/server
