#!/usr/bin/env bash
# Build apps/kb-web and copy its dist/ into apps/backend/internal/webui/dist, where the
# backend embeds it (go:embed). Run before `go build` to ship the web UI in kbase-server;
# without it the binary still builds and serves the landing page at /.
#
#   scripts/build-web-embed.sh            # pnpm install --frozen-lockfile, pnpm build, copy
#   SKIP_WEB_INSTALL=1 scripts/...        # reuse an existing node_modules
#   SKIP_WEB_BUILD=1 scripts/...          # only copy an existing apps/kb-web/dist
#   KEEP_SOURCEMAPS=1 scripts/...         # also embed *.map files (left out by default)
#
# The Docker build (apps/backend/Dockerfile) and the homelab Dagger pipeline do the same.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
web="$root/apps/kb-web"
embed="$root/apps/backend/internal/webui/dist"

pnpm_cmd() {
	if command -v pnpm >/dev/null 2>&1; then
		pnpm "$@"
	else
		corepack pnpm "$@"
	fi
}

if [[ "${SKIP_WEB_BUILD:-}" != 1 ]]; then
	if [[ "${SKIP_WEB_INSTALL:-}" != 1 ]]; then
		(cd "$web" && pnpm_cmd install --frozen-lockfile)
	fi
	(cd "$web" && pnpm_cmd build)
fi

if [[ ! -f "$web/dist/index.html" ]]; then
	echo "build-web-embed: $web/dist/index.html missing; did the build run?" >&2
	exit 1
fi

# Replace the previous bundle but keep the tracked placeholder.
mkdir -p "$embed"
find "$embed" -mindepth 1 -depth ! -path "$embed/.gitkeep" -delete
cp -R "$web/dist/." "$embed/"
if [[ "${KEEP_SOURCEMAPS:-}" != 1 ]]; then
	find "$embed" -type f -name '*.map' -delete
fi
touch "$embed/.gitkeep"

echo "build-web-embed: embedded $(find "$embed" -type f ! -name .gitkeep | wc -l) files ($(du -sh "$embed" | cut -f1)) into $embed"
