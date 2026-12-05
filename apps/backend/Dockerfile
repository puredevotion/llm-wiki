# Build context is the repository root:
#   docker build -f apps/backend/Dockerfile -t kbase-server .
FROM golang:1.25-bookworm AS build
WORKDIR /src
COPY third_party ./third_party
COPY apps/backend ./apps/backend
# Fetch the pinned native graph library (not tracked in git).
RUN cd third_party/go-ladybug && sh download_lbug.sh
RUN cd apps/backend && CGO_ENABLED=1 go build -tags sqlite_fts5 -trimpath -ldflags="-s -w" -o /out/kbase-server ./cmd/kbase-server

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
