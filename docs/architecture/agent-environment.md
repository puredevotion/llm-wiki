# Agent Environment Plan

See ADR 0004 for the decisions. This document is the phased implementation plan.

## Topology

```
agent (via OpenRouter) --MCP /mcp--> Go backend --> connector adapters
                                        |           gmail     (Google API, OAuth)
                                        |           ha        (REST/WebSocket + config repo)
                                        |           whatsapp  (Baileys sidecar, localhost)
                                        +-- policy engine (allow / approve / deny)
                                        +-- approval queue (web + Android)
                                        +-- scheduler (cron + one-shot plans)
                                        +-- audit log -> knowledge-base provenance
```

## Phases (each test-first, 90%+ coverage per AGENTS.md)

1. **Foundation (agent safety). Done on branch `feat/phase1-policy`.** `kb.get_token` is gone. Per-agent identities, capability grants, policy engine, approval queue and audit log are implemented (see "Phase 1 design" below). Secrets via environment.
2. **Scheduler.** Task table, cron/one-shot, run history, retries, idempotency, rate and spend limits, kill switch.
3. **Home Assistant.** Read states/history; allowlisted service calls; config write path with check, git commit, rollback; hard-deny entity list.
4. **Gmail.** OAuth for thijsbaars.nl; `gmail.readonly` first, then `gmail.compose`; label-scoped visibility; drafts allowed, send needs approval by default.
5. **WhatsApp.** Baileys sidecar (secondary number); ingest messages into the knowledge base; send is draft plus approval, rate-limited.
6. **Agent runtime.** Agent definitions (role, allowed tools, schedule, model on OpenRouter), dry-run mode, run/approval dashboard in web and Android clients.

## Phase 1 design

**Identities.** Agents are `(id, name, token_hash, status, created_at)` plus grants. Tokens are random, shown once on creation, stored only as hex sha256, compared in constant time, and never logged. `KBASE_AGENT_TOKEN` stays as the bootstrap agent `admin` (in memory, not revocable) so existing installs and `agent-clients/claude-code/install.sh` keep working unchanged. `admin` holds `kb.*` allow only; connector capabilities must be granted explicitly. DB agents are managed with the admin MCP tool `kb.manage_agents` (create / list / revoke).

**Capabilities.** Naming is `<connector>.<action>[:<class>]`, lowercase: `kb.search:read`, `kb.ingest:write`, `kb.timeline:read|write`, `kb.identity:write`, admin (separate `admin.` namespace): `admin.approvals:read`, `admin.approvals:decide`, `admin.audit:read`, `admin.agents:manage`. Future connectors follow the same shape: `gmail.read`, `gmail.send`, `whatsapp.send`, `ha.service_call`, `ha.config_write`. The tool-to-capability map lives in `controllers/mcp/gate.go` (`capabilityFor`); an unmapped tool gets `unmapped.<tool>` so only a `*` grant can reach it.

**Grants.** `(pattern, tier)` with glob patterns (`kb.*`, `*:read`, `gmail.send`) and tier `allow | approve | deny`. `internal/policy` is pure: no match is deny (default deny); among matches the strictest wins (deny > approve > allow). Admin capabilities cannot be `approve` tier (treated as deny). The `admin.` namespace is only matched by an exact grant name: no wildcard (`*`, `*:read`, `kb.*`, `admin.*`) ever reaches it, and wildcard grants inside `admin.` are rejected at validation. The bootstrap `admin` agent (`kb.*`) therefore holds no admin capability.

**Single enforcement point.** One MCP receiving middleware (`Gate.middleware`) wraps every `tools/call`: authorize, then allow (run), approve (park) or deny. Wired with `mcp.WithGate`; without it the handler keeps the legacy single token.

**Approvals.** A parked call returns a normal (non-error) result `{status: "pending_approval", approval_id, ...}`. `kb.list_approvals` and `kb.decide_approval` (admin) or REST `GET /api/v1/approvals`, `POST /api/v1/approvals/{id}/decision` with `{"decision":"approve"|"deny"}`. An agent cannot decide its own request. Approve runs the stored call exactly once: only the caller that wins the atomic pending to approved transition executes; a failed execution is recorded (`result_status`), not retried. Pending approvals expire after 24 hours. Credential-looking top-level argument keys (token, secret, password, api key, authorization, credential) are stripped before an approval is stored.

**Audit.** Append-only `audit_log` (DB triggers reject UPDATE and DELETE), one row per tool call and one per executed approval: agent, tool, capability, decision, args sha256, args summary (key names and value shapes only, never content), result status, request id, approval id. Read with `kb.audit_log` or `GET /api/v1/audit` (admin).

**REST auth.** The new REST endpoints require a bearer token of an agent holding the matching capability at `allow` tier (401 unknown token, 403 missing grant). Existing REST read endpoints are unchanged (still unauthenticated).

**Storage.** Migration `migrations/000002_agent_safety.sql`; the server and bootstrap now apply every `migrations/*.sql` in name order (`Store.MigrateDir`). Repository interfaces in `internal/repositories/agents.go`; turso and in-memory implementations share one contract test (`repositories/repotest`).

**Known limits.** The audit row for an allowed call is written after it runs, so a crash in between loses that row. The legacy `token` tool argument still exists for ungated mode and is ignored in gated mode (the bearer header is the identity). Pending/approval results do not satisfy a tool's declared output schema; clients should check `status` first. Grants are replace-only (revoke and re-create an agent to change them; no grant-edit tool yet).

## Open items

- Machine and process supervision (systemd units or compose) next to Home Assistant.
- Secret storage on that machine.
- Which actions the owner promotes to unattended first.

## Resource budget (k3s pod; limits kept small so the stack also fits smaller hosts)

Measured idle `kbase-server` (before -> after capping LadybugDB):

| | Before | After |
|---|---|---|
| RSS | 124 MB | 79 MB |
| Virtual size | 8.6 TB | 4.3 GB |
| Threads | 18 | 10 |

LadybugDB defaults claim 80% of system RAM and reserve an 8 TB mmap, which can fail on hosts with strict overcommit. Limits are now set in `internal/config` and passed to `graph.NewStoreWithOptions`:

| Variable | Default |
|---|---|
| `KBASE_GRAPH_BUFFER_MB` | 128 |
| `KBASE_GRAPH_MAX_THREADS` | 2 |
| `KBASE_GRAPH_MAX_DB_MB` | 2048 |

Also set `GOMEMLIMIT` (for example `256MiB`) and a service memory cap (`MemoryMax=` in systemd) so the Go heap and cgo allocations stay bounded. `kbase-server` refuses to start with the default or empty `KBASE_AGENT_TOKEN` unless `APP_ENV=local`.
