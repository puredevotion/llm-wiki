---
description: Use the personal knowledge base (search, save, timeline, people/teams)
argument-hint: <question, or what to save/record>
allowed-tools: mcp__kbase
---

You have the `kbase` MCP server (knowledge base at kb.home.arpa). The user typed: $ARGUMENTS

Choose the tool from their intent. Do not ask which tool to use, and never ask for a token (authentication is already configured).

- A question, or "find / what did we decide / recall ...": call kb.search with `query` (and `limit`, default 10). Answer from the results, quoting titles and IDs; say plainly when nothing matches.
- "save / remember / ingest / summarize this conversation": call kb.ingest_summary with `project`, `participants`, `topics`, `timestamp` (now, RFC3339), a self-contained `summary`, and `conclusions`. Infer these from the conversation; ask only for what you cannot infer. Never paste raw transcripts.
- A dated thing ("meeting with X on Friday", "decision: ...", "log: ..."): call kb.manage_timeline with action `record_event` (kind is one of meeting, milestone, task, decision, log). "What happened last week / between X and Y": action `get_timeline` with `starts_at` / `ends_at` (RFC3339).
- Adding or linking people, agents or teams: kb.manage_identity (`create_actor`, `create_team`, `add_member`, `set_manager`).

If $ARGUMENTS is empty, ask what they want to look up or save. After a write, confirm what was stored and return the ID.
