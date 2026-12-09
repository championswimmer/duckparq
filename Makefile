.PHONY: build run test ui-install ui-dev ui-build compose-up compose-down check

build:
	go build -o bin/duckparq ./cmd/duckparq

run:
	go run ./cmd/duckparq

test:
	go vet ./...
	go test -v ./...

ui-install:
	cd web && bun install

ui-dev:
	cd web && bun run dev

ui-build:
	cd web && bun run typecheck && bun run build

compose-up:
	docker compose up --build -d

compose-down:
	docker compose down

check: test ui-build
