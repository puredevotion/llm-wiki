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
