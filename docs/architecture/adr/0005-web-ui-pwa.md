# ADR 0005: Web interface and PWA (Phase 1.5)

## Status

Accepted. The backend half (projects, tasks, overview, REST and MCP) is
implemented on `feat/tasks-projects-backend`; `apps/web` is not started in this
change. Sits between Phase 1 (agent safety) and Phase 2 (scheduler).

## Context

Today the knowledge base is reachable only through MCP (Claude Code `/kb`).
The owner wants a human-facing overview: projects, people and tasks, with
both a list view and GTD columns, usable as an installable PWA on phone and
desktop. Phase 1 adds an approval queue and audit log that also need a human
surface (approve or deny an agent's outbound email or WhatsApp message).

## Decision

Build `apps/web`, a React PWA that talks to the backend over REST
(`/api/v1/*`, bearer-protected), served same-origin by the backend binary or
as a separate static deployment behind Traefik on `kb.home.arpa`.

### Stack (same libraries as proef / druif)

Reuse the proef PWA stack so components, tooling and habits carry over:

- React 19, Vite 8, TypeScript 7, pnpm workspace
- Tamagui 3 (`@tamagui/core`, `tamagui`, `@tamagui/vite-plugin`) on
  `react-native-web`
- `vite-plugin-pwa` + workbox, `@khmyznikov/pwa-install`
- zod 4 for API response validation
- Vitest + Testing Library + Playwright; oxlint/oxfmt
- Shared UI primitives are copied/extracted from `proef/apps/pwa/src/ui`
  first; extracting a shared package is a later decision, not a blocker.

### Visual direction

Modern, futuristic: dark-first, deep ink background, a cool neon accent
(electric cyan primary, violet secondary, amber for warnings, a restrained
success green), soft glass surfaces, thin 1px luminous borders, large type
scale, tabular numerals, subtle motion respecting `prefers-reduced-motion`.
Tokens live in one Tamagui config (`src/ui/config.ts`) with light and dark
themes. Contrast must meet WCAG AA in both. This is deliberately distinct
from the proef/druif palette.

### Screens

1. **Overview**: counts and what needs attention (pending approvals, overdue
   and due-today tasks, inbox).
2. **Tasks**: list view and GTD board, switchable, same data.
   GTD columns: Inbox, To do (`next`), In progress, Waiting, Someday, Done. Drag between columns
   (`@use-gesture/react`), keyboard accessible alternative. Filters by
   project, person, context and due date.
3. **Projects**: list and detail (tasks, people, timeline events, notes).
4. **People**: actors and teams, detail with related tasks, events and notes.
5. **Approvals and audit** (from Phase 1): approve or deny pending agent
   actions, browse the audit log.
6. **Search**: backed by `kb.search` / `/api/v1/search`.

### Data model additions (backend)

Status: implemented (migration `000007_projects_tasks.sql`; `000006` belongs
to the events stream).

Tasks and projects were not first-class entities (timeline events have
`kind=task` but no status). Phase 1.5 adds, in the hexagonal layout
(`domain.Project`/`domain.Task`, ports in `repositories/tasks.go`, adapters in
`storage/turso` and `storage/memory` sharing contract tests in
`repositories/repotest`, `services.ProjectService`/`TaskService`/
`OverviewService`):

- `project` (id, name, status active|paused|done, description, metadata)
- `task` (id, title, notes, status inbox|next|in_progress|waiting|someday|done,
  project_id?, assignee_actor_id?, waiting_on_actor_id?, context?,
  due_at?, scheduled_at?, completed_at?, position for ordering)
- Optional references are stored as NULL (never an empty string) so the
  foreign keys to `projects` and `actors` hold; a dangling reference is
  checked explicitly and answered with `400`, whether or not the database
  enforces foreign keys. Indexes: status+position, project, assignee, due.
- Board semantics: `position` is the zero-based index inside the status
  column. A move (`POST /api/v1/tasks/{id}/move {status, position}`, or a
  PATCH that sets `status`/`position`) inserts at that index (clamped,
  fractions floored; no position appends) and renumbers the destination and
  source columns to 0..n-1. Entering `done` sets `completed_at`, leaving it
  clears it. Titles are required; statuses are validated in service and schema.
- Graph (best-effort, like the other services; SQL is the source of truth):
  `Project` and `Task` nodes, `Task-[IN_PROJECT]->Project`,
  `Task-[ASSIGNED_TO]->Person`, `Task-[WAITING_ON]->Person` (actors are
  `Person` nodes). Edges are created when a reference is set or changed; the
  graph port has no edge delete, so an edge to a previous project or actor
  stays until the port grows one.
- Change events: `services.ChangePublisher` (`PublishChange`) is the single
  hook point where task and project changes (created, updated, moved) are
  published. The default is a no-op; the domain-event outbox plugs in with
  `services.WithChangePublisher`.

REST (JSON, bearer, snake_case, RFC3339), all through the capability guard and
audit like every `/api/v1/*` route:

| Route | Capability |
| --- | --- |
| `GET/POST /api/v1/projects`, `GET/PATCH /api/v1/projects/{id}` | `kb.projects:read` / `kb.projects:write` |
| `GET /api/v1/tasks?status=&project_id=&assignee=&due_before=&limit=`, `GET /api/v1/tasks/{id}` | `kb.tasks:read` |
| `POST /api/v1/tasks`, `PATCH /api/v1/tasks/{id}`, `POST /api/v1/tasks/{id}/move` | `kb.tasks:write` |
| `GET /api/v1/overview` | `kb.tasks:read` |

`/api/v1/overview` returns `{counts:{inbox,next,in_progress,waiting,someday,done,projects,
people}, pending_approvals, overdue_tasks, due_today, inbox_count}`. Day
boundaries are UTC: overdue means due before today, due today means due within
today; `people` counts actors of kind `person`; `pending_approvals` comes from
the approvals queue (zero when no queue is configured).

MCP tools `kb.manage_project`, `kb.manage_task` and the read-only
`kb.list_tasks` go through the same gate (grants allow/approve/deny, audit
rows). Capability mapping: `get`/`list` actions and `kb.list_tasks` need the
`:read` capability, everything else `:write`. An approve-tier write is parked
and runs through the ungated executor once a human approves it.

Not part of this change: the web app, the `/api/v1/activity` route and
`kb.activity:read` (events stream), the domain-event outbox.

### Auth

The UI authenticates as a Phase 1 agent identity with its own token
(a `human-ui` agent with admin grants), entered once and kept in the device
keychain-equivalent (not localStorage for the long term; start with an
in-memory token plus an opt-in persisted one, revisit with passkeys later).
No anonymous access. Same-origin deployment avoids CORS.

### Offline

Read-through cache of the last overview for offline viewing. Writes while
offline are queued and replayed (the backend already has a sync-operations
log). Full offline editing is out of scope for 1.5.

## Delivery order

1. Backend: project and task entities, REST + MCP tools, tests.
2. Web scaffold: Tamagui theme, shell, auth, install prompt, CI.
3. Tasks (list, then GTD board), Projects, People.
4. Approvals and audit screens once Phase 1 lands.
5. Deployment: image build in the homelab workflow, route on `kb.home.arpa`.

## Consequences

- One more build target (Node toolchain) in CI.
- Task and project schemas become public API; migrations must be additive.
- The UI is a client of the policy engine, not a bypass: it holds a normal
  agent token and its actions are audited.
