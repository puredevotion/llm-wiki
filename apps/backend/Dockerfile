# Build context is the repository root:
#   docker build -f apps/backend/Dockerfile -t kbase-server .

# Web UI (apps/kb-web): built here and embedded into the binary by internal/webui.
# Node only lives in this stage; the runtime image carries no Node or node_modules.
FROM node:24-bookworm-slim AS web
WORKDIR /src/apps/kb-web
# pnpm version comes from package.json "packageManager" via corepack.
RUN corepack enable
COPY apps/kb-web/package.json apps/kb-web/pnpm-lock.yaml apps/kb-web/pnpm-workspace.yaml apps/kb-web/.npmrc ./
RUN pnpm install --frozen-lockfile
COPY apps/kb-web ./
RUN pnpm build && find dist -type f -name '*.map' -delete

FROM golang:1.25-bookworm AS build
WORKDIR /src
COPY third_party ./third_party
COPY apps/backend ./apps/backend
# Same layout as scripts/build-web-embed.sh produces: the bundle next to the placeholder.
COPY --from=web /src/apps/kb-web/dist/ ./apps/backend/internal/webui/dist/
# Fetch the pinned native graph library (not tracked in git).
RUN cd third_party/go-ladybug && sh download_lbug.sh
RUN test -f apps/backend/internal/webui/dist/index.html \
 && cd apps/backend && CGO_ENABLED=1 go build -tags sqlite_fts5 -trimpath -ldflags="-s -w" -o /out/kbase-server ./cmd/kbase-server

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates libstdc++6 && rm -rf /var/lib/apt/lists/* \
 && useradd --system --uid 10001 --home /data kbase && mkdir -p /data/migrations && chown -R kbase /data
# rpath baked at build time points at the source tree, so ship the library
# where the dynamic loader finds it.
COPY --from=build /src/third_party/go-ladybug/lib/dynamic/linux-amd64/liblbug.so* /usr/local/lib/
RUN ldconfig
COPY --from=build /out/kbase-server /usr/local/bin/kbase-server
COPY apps/backend/migrations /app/migrations
USER 10001
WORKDIR /data
ENV APP_ENV=production \
    KBASE_HTTP_ADDR=:8080 \
    KBASE_TURSO_DSN=file:/data/kbase.db \
    KBASE_GRAPH_DB_PATH=/data/graph \
    KBASE_MIGRATIONS_PATH=/app/migrations \
    KBASE_GRAPH_BUFFER_MB=128 \
    KBASE_GRAPH_MAX_THREADS=2 \
    GOMEMLIMIT=200MiB
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/kbase-server"]
