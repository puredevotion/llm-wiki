# Backend

Go backend for the knowledge base and virtual chief of staff.

## Responsibilities

- Own the authoritative Turso/Limbo-compatible content database and migrations.
- Own direct graph persistence through LadybugDB.
- Expose thin REST and protobuf controllers for web/mobile sync and administration.
- Expose MCP Streamable HTTP at `/mcp` for agents.
- Run ingestion, summarization, indexing, review, and re-evaluation workers.
- Maintain search/vector projections.

## Development Commands

```bash
go test ./...
go test ./internal/... -cover
go run ./cmd/kbase-server
```

The scaffold pins the official MCP Go SDK in `go.mod`.

## Web UI (embedded)

`internal/webui` embeds `internal/webui/dist` (`go:embed`) and serves the `apps/kb-web` PWA at `/`
for every path no backend route claims; `/api`, `/mcp`, `/oauth`, `/.well-known` and `/healthz` are
never answered by it. Only `dist/.gitkeep` is tracked, so `go build`/`go test` need no Node: a binary
built that way serves the old landing page at `/` and 404s other UI paths.

To ship the UI, fill the embed directory before `go build`:

```bash
scripts/build-web-embed.sh   # from the repo root: pnpm install --frozen-lockfile, pnpm build, copy dist (minus *.map)
cd apps/backend && go build -tags sqlite_fts5 ./cmd/kbase-server
```

`apps/backend/Dockerfile` and the homelab Dagger pipeline do the same in a Node build stage. Headers:
`no-cache` (with a strong ETag) on the shell, `sw.js` and `manifest.webmanifest`, one-year
`immutable` on `/assets/*`, and a CSP that allows inline scripts of `index.html` only by hash. See
[../../docs/architecture/web-static-serving.md](../../docs/architecture/web-static-serving.md).

Code changes must be developed red-green with tests written before implementation. Active backend packages should maintain 90%+ coverage; process-only wiring such as `cmd/kbase-server/main.go` may be excluded from the active package coverage target until it contains testable logic.

## Package Boundaries

See [../../docs/architecture/go-backend.md](../../docs/architecture/go-backend.md) and [../../docs/architecture/adr/0003-backend-module-boundaries.md](../../docs/architecture/adr/0003-backend-module-boundaries.md).

## Native graph library (LadybugDB)

The graph store uses the `go-ladybug` binding vendored in `third_party/go-ladybug`
(upstream v0.17.0) and the matching prebuilt native library, which is fetched, not
committed:

```sh
sh third_party/go-ladybug/download_lbug.sh   # installs liblbug v0.17.0 (static) into third_party/go-ladybug/lib
```

The script pins the library version. Keep it equal to the binding version: upstream's
older script downloaded "latest", which is how the binding (0.13.1) and the library
(0.16.1) drifted apart. The library is linked statically, so no `LD_LIBRARY_PATH` or
`.so` file is needed at run time; only `libstdc++` (present in `distroless/cc`).
