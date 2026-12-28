K8S_OVERLAY ?= external-s3

.PHONY: build run run-demo seed-demo test test\:e2e ui-install ui-dev ui-test ui-build \
	tokens-sync tokens-check \
	compose-up compose-dev compose-down \
	k8s-apply-external k8s-apply-local \
	railway-plan railway-apply \
	deploy\:compose deploy\:compose\:dev deploy\:compose\:down \
	deploy\:k8s deploy\:k8s\:local \
	deploy\:railway deploy\:railway\:plan deploy\:site site-check \
	infra-check check

build:
	go build -o bin/duckparq ./cmd/duckparq
	go build -o bin/duckparq-mcp ./cmd/duckparq-mcp

run:
	go run ./cmd/duckparq

seed-demo:
	./scripts/seed-demo.sh

run-demo:
	DUCKPARQ_DB_PATH=./data/demo/duckparq.duckdb DUCKPARQ_ADMIN_PASSWORD=duckparq go run ./cmd/duckparq -demo

test:
	go vet ./...
	go test -v ./...

test\:e2e:
	./scripts/e2e-collection-parity.sh

ui-install:
	cd web && bun install

ui-dev:
	cd web && bun run dev

ui-test:
	cd web && bun run test

ui-build:
	cd web && bun run typecheck && bun run build

tokens-sync:
	./scripts/sync-design-tokens.sh

tokens-check:
	./scripts/sync-design-tokens.sh --check

deploy\:compose:
	docker compose up --build -d

deploy\:compose\:dev:
	docker compose --profile local-s3 -f docker-compose.yml -f deploy/compose/docker-compose.local-s3.yml up --build -d

deploy\:compose\:down:
	docker compose --profile local-s3 down

deploy\:k8s:
	kubectl apply -k deploy/k8s/overlays/$(K8S_OVERLAY)

deploy\:k8s\:local:
	kubectl apply -k deploy/k8s/overlays/local-minio

deploy\:railway\:plan:
	env _=railway railway config plan --file deploy/railway/railway.ts

deploy\:railway:
	env _=railway railway config apply --file deploy/railway/railway.ts $(RAILWAY_APPLY_FLAGS)

deploy\:site:
	railway up ./site --path-as-root --website --service duckparq-site --environment production

site-check:
	./scripts/validate-site-seo.py

# Legacy aliases
compose-up: deploy\:compose
compose-dev: deploy\:compose\:dev
compose-down: deploy\:compose\:down
k8s-apply-external: deploy\:k8s
k8s-apply-local: deploy\:k8s\:local
railway-plan: deploy\:railway\:plan
railway-apply: deploy\:railway

infra-check:
	docker compose config --quiet
	docker compose --profile local-s3 -f docker-compose.yml -f deploy/compose/docker-compose.local-s3.yml config --quiet
	./scripts/validate-site-seo.py
	cd deploy/railway && bun run check
	@if command -v kubectl >/dev/null 2>&1; then \
		kubectl kustomize deploy/k8s/overlays/external-s3 >/dev/null && \
		kubectl kustomize deploy/k8s/overlays/local-minio >/dev/null; \
	else \
		echo "kubectl not installed; skipping kustomize render check"; \
	fi

check: test tokens-check ui-test ui-build infra-check
