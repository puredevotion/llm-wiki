---
description: Use the personal knowledge base (search, save, timeline, tasks/projects, people/teams)
argument-hint: <question, or what to save/record>
allowed-tools: mcp__kbase
---

You have the `kbase` MCP server (knowledge base at kb.home.arpa). The user typed: $ARGUMENTS

Choose the tool from their intent. Do not ask which tool to use, and never ask for a token (authentication is already configured).

- A question, or "find / what did we decide / recall ...": call kb.search. Search is keyword-based (stemmed, prefix), not meaning-based, so you are the semantic layer: use a short `query` of 1-6 distinctive words, not the whole question. If results are empty or thin, expand and retry: search again with synonyms and related terms (for example "release" then "deploy", "rollout"), run several searches, and merge. Optional `limit` (default 10) and `kinds` (zettel, topic, source, event, company). Results are ordered by score, each with a kind and a snippet with matches in [brackets]; judge relevance yourself. Answer quoting titles and IDs; say plainly when nothing matches after a few tries.
- "save / remember / ingest / summarize this conversation": call kb.ingest_summary with `project`, `participants`, `topics`, `timestamp` (now, RFC3339), a self-contained `summary`, and `conclusions`. Infer these from the conversation; ask only for what you cannot infer. Never paste raw transcripts.
- A dated thing ("meeting with X on Friday", "decision: ...", "log: ..."): call kb.manage_timeline with action `record_event` (kind is one of meeting, milestone, task, decision, log, news). "What happened last week / between X and Y": action `get_timeline` with `starts_at` / `ends_at` (RFC3339). An event about a project or person (a session, meeting, decision) belongs on their timeline: after `record_event`, call `relate_event` with `target_kind` `Project` or `Person`, `target_id` and `rel_type` `HAPPENED_DURING` (project) or `INVOLVES` (person). Project and person pages show these events, oldest first; the technical log is only the "Audit log".
- A task, todo or project ("todo: ...", "remind me to ...", "add a task ...", "new project ...", "mark X done", "move X to waiting"): call kb.manage_task (actions `create`, `update`, `move`, `complete`, `get`) and kb.manage_project (`create`, `update`, `get`, `list`). Task status is GTD: inbox (default for a quick capture), next (shown as "To do"), in_progress, waiting, someday, done. Give `due_at` as RFC3339 when a date is stated. To change a task, find its `task_id` with kb.list_tasks first; use `clear` to empty an optional field. Do not use kb.manage_timeline for todos.
- "What's on my list / what is due / what am I waiting on / what's in my inbox": call kb.list_tasks with `status`, `project_id`, `assignee` (actor ID) or `due_before` (RFC3339) filters, and summarise grouped by status.
- "Who is X / what happened with company X": call kb.manage_company with action `get` and `company` (ID or any spelling of the name) for the profile, parent, subsidiaries and news events newest first, plus kb.search for related notes. `list` finds companies by `query`; `upsert` adds or enriches a profile. To import a weekly news report (events + companies) use kb.import_feed once with the whole payload; it is idempotent.
- Adding or linking people, agents or teams: kb.manage_identity (`create_actor`, `create_team`, `add_member`, `set_manager`).

If $ARGUMENTS is empty, ask what they want to look up or save. After a write, confirm what was stored and return the ID.
