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

1. **Foundation (agent safety). Implemented on `feat/phase1-policy` plus the review fixes on `feat/phase1-policy-fixes`; not merged yet.** `kb.get_token` is gone. Per-agent identities (machine and human), capability grants, policy engine, human-only approvals, audit log and authenticated REST are implemented (see "Phase 1 design" below). Secrets via environment.
2. **Scheduler.** Task table, cron/one-shot, run history, retries, idempotency, rate and spend limits, kill switch.
3. **Home Assistant.** Read states/history; allowlisted service calls; config write path with check, git commit, rollback; hard-deny entity list.
4. **Gmail.** OAuth for thijsbaars.nl; `gmail.readonly` first, then `gmail.compose`; label-scoped visibility; drafts allowed, send needs approval by default.
5. **WhatsApp.** Baileys sidecar (secondary number); incoming messages are stored and their authors become people (ADR 0009); send is draft plus approval, rate-limited.
6. **Agent runtime.** Agent definitions (role, allowed tools, schedule, model on OpenRouter), dry-run mode, run/approval dashboard in web and Android clients.

## Phase 1 design

**Identities.** Agents are `(id, name, kind, token_hash, status, created_by, created_at)` plus grants. `kind` is `machine` (LLMs, automations) or `human`; only humans decide approvals or manage agents. Tokens are random, shown once on creation, stored only as hex sha256, looked up by the indexed `token_hash`, and never logged. Two bootstrap principals live in memory and cannot be revoked through the API:

| Env | Principal | Kind | Grants |
|---|---|---|---|
| `KBASE_AGENT_TOKEN` | `admin` | machine | `kb.*` allow |
| `KBASE_HUMAN_TOKEN` (optional) | `owner` | human | the four `admin.*` capabilities (exact) plus `kb.*` allow |

`KBASE_HUMAN_TOKEN` is skipped (no human bootstrap, approvals cannot be decided) when unset, equal to the default token or equal to `KBASE_AGENT_TOKEN`. The owner also holds `kb.*`, `gmail.*`, `calendar.*`, `signal.*` and `whatsapp.*` at allow because a creator can only delegate what it holds itself (see Agents), and so it can use the REST read endpoints. Delegating them through a wildcard grant at allow does not bypass the approval floor (see Capabilities).

**Agents.** Created, listed and revoked only over REST by a human holding `admin.agents:manage`: `GET /api/v1/agents`, `POST /api/v1/agents` `{name, kind?, grants}` (returns `{agent, token}`; token shown once), `POST /api/v1/agents/{id}/revoke`. There is no MCP tool for this, so an LLM can never mint an agent or see a token. `AgentService.Create` records `created_by` and refuses any allow/approve grant the creator does not itself hold at allow tier: an exact grant must evaluate to allow for the creator; a wildcard grant (only `*` wildcards) must be covered by one of the creator's allow grants and must not overlap any of its approve or deny grants. Deny grants are always accepted.

**Capabilities.** Naming is `<connector>.<action>[:<class>]`, lowercase: `kb.search:read`, `kb.ingest:write`, `kb.timeline:read|write`, `kb.identity:read|write`, `kb.sync:read|write`, `kb.graph:read`; admin (separate `admin.` namespace): `admin.approvals:read`, `admin.approvals:decide`, `admin.audit:read`, `admin.agents:manage`. Mail and calendar (`kb.mail`, `kb.calendar`, implemented): `gmail.read` (search, get), `gmail.draft` (draft, saved to Drafts, nothing sent), `gmail.send` (send), `calendar.read` (list), `calendar.write` (create, update), `calendar.delete` (delete). Credentials come from the connected account (`ConnectorService.Credentials`); a missing connector returns "connector not configured". Built-in approval floor (`policy.Floor`, applied by the gate): `gmail.send`, `signal.send`, `whatsapp.send`, `calendar.delete` and `calendar.write` with action `update` are parked for approval even when a grant says allow; creating events, reads and drafts follow the grant. One opt-out exists, chosen by the owner when creating an agent: an exact-name allow grant for `signal.send` or `whatsapp.send` (not `signal.*`, `whatsapp.*`, `*`) sends without parking, so a message the owner asks for in chat needs no second approval. Deny and approve grants still win, human principals hold only wildcards and stay floored, and `gmail.send` and the calendar floors have no opt-out. Such an agent can send to any recipient: untrusted message or mail text it reads could try to steer it, so give the grant only to an agent the owner talks to directly. Mail and event text is untrusted data (tool descriptions and a `notice` field say so); results are capped (25 mail hits, 50 events, bodies truncated to 8000 characters by default) and errors scrub secrets. Future connectors follow the same shape: `whatsapp.send`, `ha.service_call`, `ha.config_write`. The MCP tool-to-capability map lives in `controllers/mcp/gate.go` (`capabilityFor`); an unmapped tool gets `unmapped.<tool>` so only a `*` grant can reach it.

**Grants.** `(pattern, tier)` with glob patterns (`kb.*`, `*:read`, `gmail.send`) and tier `allow | approve | deny`. `internal/policy` is pure: no match is deny (default deny); among matches the strictest wins (deny > approve > allow). The `admin.` namespace is only matched by an exact grant name: no wildcard (`*`, `*:read`, `kb.*`, `admin.*`) ever reaches it, and wildcard grants inside `admin.` are rejected at validation. Admin capabilities cannot be `approve` tier (treated as deny).

**Enforcement points.** MCP: one receiving middleware (`Gate.middleware`) wraps every `tools/call`: authorize, then allow (run), approve (park) or deny. REST: one guard (`rest.withCapability`) wraps every `/api/v1/*` route; only `/` and `/healthz` are open. REST needs allow tier (nothing is parked over REST). Route capabilities: `POST sync/operations` `kb.sync:write`; `sync/changes`, `sync/bootstrap` `kb.sync:read`; `graph` `kb.graph:read`; `search`, `zettels/{id}` `kb.search:read`; `timeline`, `events/{id}` `kb.timeline:read`; `actors`, `teams`, `organizations` `kb.identity:read`; approvals/audit/agents use the `admin.*` capabilities. Without per-agent identities (ungated/legacy wiring) both MCP and REST require the shared `KBASE_AGENT_TOKEN` and fail closed when none is configured. The web client sends `VITE_API_TOKEN` as bearer.

**Approvals.** A parked call returns a normal (non-error) result `{status: "pending_approval", approval_id, ...}`. Calls whose top-level arguments contain credential-looking keys (token, secret, password, api key, authorization, credential) are refused at park time with a clear error; nothing is stored or stripped. The approval stores the args unchanged and `args_hash` (sha256 of the canonical JSON). Agents granted `admin.approvals:read` can watch with `kb.list_approvals`; deciding is REST-only and human-only: `POST /api/v1/approvals/{id}/decision` `{"decision":"approve"|"deny"}` (403 for machines and for the requester itself). On approve the requester is reloaded and the policy re-evaluated; if it is missing, revoked or no longer holds the capability at approve/allow, the approval ends `denied` with `result_status=rejected_policy` (REST 409). Right before execution the args are re-hashed and must match `args_hash` (`rejected_args_mismatch` otherwise). Only the caller that wins the atomic pending to approved transition executes, exactly once; a failed execution is recorded, not retried. Pending approvals expire after 24 hours. Approvals parked before `args_hash` existed have an empty hash and will be refused on approve (fail closed).

**Audit.** Append-only `audit_log` (DB triggers reject UPDATE and DELETE). Every gated MCP call and REST request writes a `deny` row, or an `attempt` row before running and a result row after (same `request_id`); a non-read call is refused if the attempt row cannot be written. Audit writes use `context.WithoutCancel`, so a client disconnect cannot skip them. Approval decisions write rows with `decided_by`: deny (`denied`), approve (`approved` before execution and the result after), policy/args rejection (`denied`), expiry (`expired`, `decided_by=system`, exactly once). Rows hold agent, tool (`METHOD /pattern` for REST), capability, decision, args sha256, args summary (key names and value shapes only, never content), result status, request id, approval id, decided_by. Read with `kb.audit_log` or `GET /api/v1/audit` (`admin.audit:read`).

**Storage.** Migrations run once each, in name order, in a transaction, recorded in `schema_migrations(version, applied_at)` (`Store.MigrateDir`); the first error stops the run and `kbase-server` exits non-zero. A database migrated by the old runner (tables present, no `schema_migrations`) is adopted: `000001`/`000002` are recorded without re-execution when their tables exist. `000003` adds `agents.kind`/`created_by`, `000004` `approvals.args_hash`, `000005` `audit_log.decided_by`. Local SQLite (`file:`) DSNs get `_journal_mode=WAL` and `_busy_timeout=5000`. Repository interfaces in `internal/repositories/agents.go`; turso and in-memory implementations share one contract test (`repositories/repotest`).

**Known limits.** No hash chain on `audit_log` yet (append-only triggers only; a chain needs serialized writers and a verifier, deferred). The REST audit records query parameter names/shapes only, not request bodies. Between the policy re-check and execution of an approval there is a small window in which a revocation is not seen. The legacy `token` tool argument still exists for ungated mode and is ignored in gated mode. Pending/approval results do not satisfy a tool's declared output schema; clients should check `status` first. Grants are replace-only (revoke and re-create an agent to change them). The Android client (`apps/android`, `NetworkModule.kt`) does not send a bearer token yet and will get 401 from `/api/v1/*`.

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


## Data handling: messages

WhatsApp and Signal messages (up to `KBASE_MESSAGES_MAX`, default 25000, both channels
together) are stored in the `messages` table on the kbase persistent volume, with their
text, sender, chat, direction and times, and no attachment bytes. The text is untrusted
third-party content and is never logged. The owner can search them (`GET /api/v1/messages`)
and purge a person or chat (`DELETE /api/v1/messages?sender=` or `?chat=`). Details and the
limits of what the bridges provide are in [ADR 0009](adr/0009-contacts-and-message-store.md).
