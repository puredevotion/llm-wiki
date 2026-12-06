# Quick capture/query from any shell. Source from ~/.zshrc:
#   source ~/www/llm-wiki/agent-clients/claude-code/kb.zsh
export NODE_EXTRA_CA_CERTS="${NODE_EXTRA_CA_CERTS:-$HOME/.claude/kbase-ca.crt}"
kb() {
  [ $# -gt 0 ] || { echo "usage: kb <text to save, or a question>" >&2; return 2; }
  claude -p "/kb $*" --allowedTools "mcp__kbase" --model haiku
}
