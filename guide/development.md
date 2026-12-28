# Architecture and development

[← Back to the README](../README.md)

- [Architecture](#architecture)
- [Development](#development)

## Architecture

```
            ┌──────────── noct (one process) ────────────┐
 browser ──▶│ HTTP API (oapi-codegen, OpenAPI-validated) │
 scripts ──▶│   │                 ▲                       │
            │   ▼                 │ SSE                   │
            │ runner ──▶ checkers (http/tcp/ping/dns/     │
            │   │         docker/ │                       │
            │   │         memory/ │                       │
            │   │         disk/   │                       │
            │   ▼         metric) │                       │
            │ state machine ──▶ stats writer ──▶ SQLite   │
            │                     │  (single writer, WAL) │
            │                     ▼                       │
            │               notify queue ──▶ Discord,     │
            │                                 Telegram,   │
            │                                 ntfy,       │
            │                                 email,      │
            │                                 webhook     │
            └─────────────────────────────────────────────┘
```

- **Scheduling.** The scheduler spreads monitors over their interval with jitter. A pool
  of 50 workers runs the checks, and docker monitors have a second pool of 50. A panic in one
  check does not stop the loop.
- **Writes.** All writes go through one SQLite connection (WAL mode). The stats writer
  batches heartbeats and rollups into short transactions. Readers use a separate pool.
  If a transaction fails, the writer keeps up to 10,000 heartbeats in memory and retries
  every second. Until they are written, pausing, resuming or resetting a monitor fails.
- **Events after commit.** The writer publishes events only after the data is
  committed, so a client that refetches on an event reads the same state.
- **Generated code.** Code generation keeps the layers in step:
  - `sqlc` generates the queries from [`internal/store/queries`](../internal/store/queries);
  - `oapi-codegen` generates the server interface from
    [`api/openapi.yaml`](../api/openapi.yaml);
  - `openapi-typescript` generates the web client types from the same file.

| Path | Contents |
|---|---|
| `cmd/noct` | Entry point and the `reset-password`, `backup` and `healthcheck` commands |
| `internal/api` | HTTP handlers, auth and CSRF middleware, SSE, container endpoints |
| `internal/auth` | Passwords, sessions, API keys, the login rate limit and proxy settings |
| `internal/check` | One checker per monitor type |
| `internal/maintenance` | When a maintenance window is active, and which monitors it covers |
| `internal/monitor` | Status state machine |
| `internal/runner`, `internal/scheduler` | Check scheduling and live monitor state |
| `internal/stats` | Heartbeat writer and rollups |
| `internal/notify` | Alert channels and the delivery queue |
| `internal/domain` | Domain expiry dates from the registries, and their alerts |
| `internal/docker` | Read-only Docker Engine API client |
| `internal/memory` | Memory readings of the host and containers |
| `internal/purge` | Retention job |
| `internal/realtime` | Sends live events to SSE clients |
| `internal/store` | SQLite access, migrations (goose) and generated queries |
| `internal/webui` | Serves the embedded web UI, also under a sub-path, and the public status page |
| `web` | SvelteKit (Svelte 5) single-page app, Tailwind and shadcn-svelte |

## Development

Requirements: Go 1.26+, Node 26 and pnpm 11.

```bash
(cd web && pnpm install)   # once, and after web/pnpm-lock.yaml changes
make dev      # API on :8080 plus the Vite dev server
make gen      # regenerate sqlc, oapi-codegen and TypeScript types; commit the result
make build    # bin/noct with the web UI embedded (-tags embed)
make docker   # image noct:dev for this machine (ARCH=amd64 for another)
```

To change the API, edit `api/openapi.yaml`, run `make gen`, then implement the new
method on `internal/api.Server`. The build fails until every operation has a handler.

Checks, the same ones CI runs:

```bash
make lint     # go vet, golangci-lint (version pinned in the Makefile), pnpm lint
make test     # go test -race, pnpm check, pnpm test
PURGE_1M=1 go test -run Million ./internal/purge   # 1M-row purge benchmark
```

CI runs `make gen` and fails if that changes or adds a file. It then runs `make lint`,
`make test` and `make build`, and checks that the built image serves the API and the web
UI, at the root and under a sub-path. The race detector needs cgo and a C compiler.

Pushing a tag `vX.Y.Z` publishes a release: `.github/workflows/release.yml` runs GoReleaser
(`.goreleaser.yaml`), which builds the binaries and the multi-arch image. A tag such as
`v0.1.0-rc.1` makes a pre-release and does not move the image tag `latest`.

To report a vulnerability, see [`SECURITY.md`](../SECURITY.md).
