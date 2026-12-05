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

1. **Foundation.** Remove/gate `kb.get_token`. Agent identities (identity plane), capability grants, policy engine, approval queue, audit log, secrets via environment.
2. **Scheduler.** Task table, cron/one-shot, run history, retries, idempotency, rate and spend limits, kill switch.
3. **Home Assistant.** Read states/history; allowlisted service calls; config write path with check, git commit, rollback; hard-deny entity list.
4. **Gmail.** OAuth for thijsbaars.nl; `gmail.readonly` first, then `gmail.compose`; label-scoped visibility; drafts allowed, send needs approval by default.
5. **WhatsApp.** Baileys sidecar (secondary number); ingest messages into the knowledge base; send is draft plus approval, rate-limited.
6. **Agent runtime.** Agent definitions (role, allowed tools, schedule, model on OpenRouter), dry-run mode, run/approval dashboard in web and Android clients.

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
