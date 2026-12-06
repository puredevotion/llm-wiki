# ADR 0006: Event-Driven Activity (who did what, when, connected to whom)

## Status

Accepted. Implemented on `feat/events-projector`, pending merge.

## Context

The audit log (ADR 0004) says what each agent called. The owner also wants to
ask "who did what, when, and connected to whom" across the two read models the
system already has: the timeline (`events` table, `TimelineService`) and the
knowledge graph (LadybugDB). Writing to SQL, the timeline and the graph from
every service would couple them and leave the stores disagreeing after a
partial failure.

## Decision

Services record a **domain event** in the same transaction as the state change
they describe. A **projector** turns events into the timeline and graph
asynchronously. A read-only **activity query** joins the two.

```
services (gateway, agents, ingestion)
   |  one tx: audit/approval/agent row + domain_events row
   v
domain_events (outbox, SQL)  --polled by-->  Projector  -->  timeline (events table)
                                                        -->  graph (Actor, Action, Approval)
GET /api/v1/activity, MCP kb.activity  -->  ActivityService --> ActivityQuery port
                                              (storage/activity joins graph + event store)
```

### Events

`domain.DomainEvent{ID, Type, ActorID, SubjectID, SubjectKind, OccurredAt,
RequestID, Payload}`. Types: `agent.tool_called`, `approval.requested`,
`approval.decided` (approved, denied, expired; expiry is decided by
`system`), `approval.executed`, `agent.created`, `agent.revoked`, and
`knowledge.ingested`. The set is open: add a constant and a projector case for
`task.*` or `project.*` later; unknown types still reach the timeline.

Ports (`internal/repositories/events.go`): `EventPublisher`, `EventOutbox`
(pending, mark published or failed, query, get), `Transactor`, `ActivityGraph`
and `ActivityQuery`. Adapters: turso (migration `000006_domain_events`) and an
in-memory store, both proven by the shared contract tests in `repotest`
(including atomicity: a failing event write rolls the audit row back).

### Transactions

`Transactor.WithTx` carries the transaction in `ctx`; the turso agent, approval,
audit and actor repositories use it when present. Atomic units:

- `Record`: audit row + `agent.tool_called`.
- `Park`: approval row + `approval.requested`.
- expiry: status change + audit row + `approval.decided` for every expired
  approval (if an event cannot be written, they stay pending).
- deny and policy re-check rejection: status change + audit row + event.
- decision audit rows (approve, executed): audit row + event.
- `AgentService.Create`: agent + actor row + `agent.created`; `Revoke`: status
  + `agent.revoked`.

Events are emitted from services only, never controllers. Context plumbing
(`services.WithCall`) lets the MCP gate tell services which agent and request a
call belongs to; approved calls run as their requester with request id
`exec_<approval id>`.

### Projector

`services.Projector` runs as a goroutine started by `cmd/kbase-server`
(interval `KBASE_PROJECTOR_INTERVAL_MS`, default 2000) and stops with the
process context. Per event it writes:

- a timeline event `evt_<event id>` (kind `log`), `created_by` the actor, metadata `request_id`,
  `capability`, `decision`, `result`, `tool`;
- graph nodes and edges: `Actor-[PERFORMED]->Action`, `Action-[ON]->entity`
  (zettel, source, project, topic, actor), `Action-[REQUESTED_APPROVAL]->Approval`,
  `Actor-[DECIDED]->Approval`, `Approval-[EXECUTED_AS]->Action`,
  `Actor-[CREATED]->Actor`.

An Action node is `act_<request id>` (or the event id when there is no
request), so a tool call, the approval it parked and what it ingested share one
node. `ON` is a reserved word in Cypher and is backtick-quoted.

It is at-least-once and idempotent: nodes are upserts, edges use `MERGE`, the
timeline entry id derives from the event id and is skipped when present.
Failures increment `attempts` and store `last_error`; the event is retried on
later polls until 10 attempts and never blocks later events. Metrics are log
lines (`projector batch projected= failed= duration_ms=`). The graph
visualisation (`FetchGraph`) ignores the activity node types.

### Query

`GET /api/v1/activity?entity=&actor=&from=&to=&limit=` (capability
`admin.activity:read`, audited like every API route) and the read-only MCP tool
`kb.activity` return `[{id, type, actor_id, actor_name, subject_kind,
subject_id, occurred_at, request_id, summary, related:[{kind,id,name}]}]`
newest first. `entity` matches events about or by the entity, plus the actions
the graph connects to it (directly or through one hop). Cypher lives in
`storage/graph`, SQL in `storage/turso`; `storage/activity` only joins the two
behind the `ActivityQuery` port.

### Privilege boundary

Audit-derived events (`agent.tool_called`, `approval.*`, `agent.created`,
`agent.revoked`) name which agent called which tool, decisions, approvals and
agent management. ADR 0004 keeps that data behind the exact-match, admin-only
`admin.audit:read`. So the activity query and the MCP `kb.activity` tool are
guarded by `admin.activity:read`, an exact-match admin capability that no
`kb.*` wildcard reaches, and these event types are projected to the graph only,
never to the general timeline readable with `kb.timeline:read`. Only
non-audit events (`knowledge.ingested`, open types) reach the timeline.

### Identity link

`AgentService.Create` also saves a `domain.Actor` with the agent's id (kind
`agent`; human principals are `person`, matching the actors table check).
Bootstrap `admin` and `owner` get actor rows at startup (idempotent), and the
projector saves the actor row of any agent it references.

## Consequences and known gaps

- Successful `:read` calls and `attempt` audit rows stay in the audit log only;
  emitting them would flood the feed whenever the web UI polls. Denied or
  failed reads do emit.
- The approve path of `Decide` is not one transaction: the atomic
  pending-to-approved transition runs before the args-hash check and the
  executor (which may call other stores), so only its audit rows and events
  are atomic. `knowledge.ingested` is written after the note, not with it
  (ingestion spans SQL, graph and vectors); if the event write fails the caller
  gets an error although the note exists.
- The in-memory adapter serialises transactions and restores a snapshot on
  failure; it does not isolate concurrent plain writes.
- One projector instance is assumed. Two would project the same event twice,
  which idempotency tolerates but wastes work. Events past the retry limit stay
  unpublished with `last_error` until an operator resets `attempts`.
- Action nodes accumulate (one per written call). A retention policy for
  `domain_events` and the graph is not designed yet.
- Direct REST writes (`/api/v1/sync/operations`) are attributed through
  `agent.tool_called` only; they do not set a call context for services.

## Addendum: task and project events (Phase 1.5 integration)

`ProjectService` and `TaskService` (enabled with `services.WithDomainEvents`) write
`project.created`, `project.updated`, `task.created`, `task.updated`, `task.moved` and
`task.completed` to the outbox in the same transaction as the row. A failed outbox write rolls
the change back. The actor and request id come from `services.CallInfo` on the context, attached
by the MCP gate and by the REST capability guard (the request id equals the audit rows' id, so
the tool-call action node is shared). The projector adds `Actor-[PERFORMED]->Action`,
`Action-[ON]->Task` and `Action-[ON]->Project` edges; the `ON` relationship table now also
allows `Action -> Task`, so a graph database created before this change must be rebuilt (it is a
projection of the outbox). `task.completed` is emitted when a task enters `done`; leaving `done`
is a `task.moved`.
