#!/bin/sh
# Installs the /kb command and the kbase MCP server for the current user.
#
# Needs: the agent token in ~/.kbase-agent-token, and kb.home.arpa reachable on
# the LAN. The home.arpa certificate is signed by the homelab step-ca; the root
# is copied to ~/.claude/kbase-ca.crt and Claude Code must be started with
# NODE_EXTRA_CA_CERTS pointing at it (or install the root into the system store).
#
#   KBASE_URL   default https://kb.home.arpa/mcp
#   KBASE_CA    path to the step-ca root (default: homelab checkout)
set -eu
here=$(cd "$(dirname "$0")" && pwd)
token_file="${KBASE_TOKEN_FILE:-$HOME/.kbase-agent-token}"
ca_src="${KBASE_CA:-$HOME/www/homelab/secrets/step-ca-root.crt}"
[ -r "$token_file" ] || { echo "missing $token_file" >&2; exit 1; }
[ -r "$ca_src" ] || { echo "missing CA root $ca_src (set KBASE_CA)" >&2; exit 1; }

mkdir -p "$HOME/.claude/commands"
cp "$here/kb.md" "$HOME/.claude/commands/kb.md"
cp "$ca_src" "$HOME/.claude/kbase-ca.crt"

claude mcp remove kbase --scope user >/dev/null 2>&1 || true
claude mcp add --scope user --transport http kbase "${KBASE_URL:-https://kb.home.arpa/mcp}" \
	--header "Authorization: Bearer $(cat "$token_file")"

echo "Installed /kb and the kbase MCP server."
echo "Start Claude Code with the homelab CA trusted, e.g. add to your shell profile:"
echo '  export NODE_EXTRA_CA_CERTS="$HOME/.claude/kbase-ca.crt"'
