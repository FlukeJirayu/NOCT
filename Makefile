VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
GOLANGCI_LINT := go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: gen notices build test lint dev docker

# Regenerate code from api/openapi.yaml. CI fails if this changes or adds a file.
gen:
	go tool sqlc generate
	go tool oapi-codegen -config api/oapi-codegen.yaml api/openapi.yaml
	cd web && pnpm exec openapi-typescript ../api/openapi.yaml -o src/lib/api/schema.d.ts

# Rebuild licenses/THIRD-PARTY-NOTICES.txt after a dependency change. CI fails if this changes it.
notices:
	cd web && node scripts/notices.ts

# Single binary with the web UI embedded.
build:
	cd web && pnpm build
	go build -tags embed -trimpath -ldflags "$(LDFLAGS)" -o bin/noct ./cmd/noct

# Linux image for this machine's architecture (ARCH=amd64 for another), tagged noct:dev.
ARCH ?= $(shell go env GOARCH)
docker:
	cd web && pnpm build
	rm -rf dist/docker && mkdir -p dist/docker
	CGO_ENABLED=0 GOOS=linux GOARCH=$(ARCH) go build -tags embed -trimpath -ldflags "$(LDFLAGS)" -o dist/docker/linux/$(ARCH)/noct ./cmd/noct
	mkdir -p dist/docker/deploy && cp -R deploy/docker-data dist/docker/deploy/
	cp -R LICENSE NOTICE licenses dist/docker/
	docker build --platform linux/$(ARCH) -t noct:$(VERSION) -t noct:dev -f Dockerfile dist/docker

test:
	go test -race -timeout 30m ./...
	cd web && pnpm check && pnpm test

lint:
	go vet ./...
	$(GOLANGCI_LINT) run ./...
	cd web && pnpm lint

# Go API on :8080, Vite on :5173 proxying /api to it. Ctrl-C stops both.
dev:
	trap 'kill 0' EXIT; go run ./cmd/noct & cd web && pnpm dev
