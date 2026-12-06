# ADR 0004: Autonomous Agent Environment

## Status

Proposed. Phase 1 (agent safety: machine and human identities, grants with an exact-match admin namespace, policy engine, human-only approvals with re-check and args hash, audit log written before execution, authenticated REST, versioned migrations) is implemented on `feat/phase1-policy` with review fixes on `feat/phase1-policy-fixes`, pending merge; see `docs/architecture/agent-environment.md`. Event-driven activity (domain events outbox, projector, activity query) is implemented on `feat/events-projector` (ADR 0006), pending merge. Later phases are not started.

## Context

The owner wants autonomous agents that read and write Gmail (Google Workspace, thijsbaars.nl), manage Home Assistant (including planning and recurring tasks), and read and send WhatsApp messages through a bridge. ADR 0002 already defines the MCP layer as the only controlled agent surface.

## Decisions

1. **Single gateway.** All connectors sit behind the Go backend. Agents reach them only through MCP tools (`/mcp`). MCP handlers call services; services call connector adapters. No agent holds provider credentials.
2. **Deployment.** The backend, scheduler, and bridge run as workloads on the homelab k3s cluster (blue/green nodes), packaged as OCI images in the Zot registry and delivered through ArgoCD. They reach Home Assistant over the LAN. (An earlier draft placed them on the HA host itself; that host has 3.7 GB RAM shared with Home Assistant.) Inference uses OpenRouter (HTTPS egress only; API key from environment).
3. **WhatsApp.** Baileys-based bridge, run as a sidecar process on a secondary number if possible. Unofficial: ban risk is accepted by the owner. The backend talks to the bridge over localhost HTTP only.
4. **Autonomy.** Tiered policy per agent, per connector, per action: `allow`, `approve` (queued for human approval), `deny`. Defaults: reads `allow`; drafts `allow`; outbound email/WhatsApp `approve` until the owner promotes specific rules (for example, replies to an allowlisted contact).
5. **Home Assistant writes.** Agents write config directly (automations, scripts, packages, dashboards). Mitigations: config check (`ha core check`) before reload, git-tracked config with an automatic commit per change, one-step rollback, and a hard deny list for locks, alarm, and garage entities that always requires approval.
6. **Scheduler.** Durable task store with cron and one-shot plans, run history, retries, idempotency keys, per-agent rate and spend limits, and a global kill switch.
7. **Audit.** Every tool call is recorded (agent, tool, arguments hash, policy decision, result) and linked to knowledge-base provenance. Each audit row, approval and approval decision also writes a domain event in the same transaction; a projector turns events into timeline entries and graph edges (Actor-PERFORMED->Action-ON->entity, approvals, agent creation) so "who did what, when, connected to whom" is queryable (`GET /api/v1/activity`, MCP `kb.activity`, both behind the admin capability `admin.activity:read`). See ADR 0006.

## Consequences

- Inbound email and WhatsApp content is untrusted. An agent that reads untrusted content must not also hold unattended outbound or physical-action powers. Policy enforces this by separating read-untrusted and act-external capabilities per agent.
- Direct HA writes make the git-per-change and config-check steps mandatory, not optional.
- The existing `kb.get_token` tool must be removed or gated before any connector ships.
