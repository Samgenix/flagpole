.PHONY: test up down

test:
	go test ./...

up:
	docker compose up -d --wait

down:
	docker compose down
