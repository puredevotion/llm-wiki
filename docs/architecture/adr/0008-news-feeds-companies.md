# ADR 0008: News feeds as news events linked to company profiles

## Status

Accepted. Implemented on `feat/feeds-companies`, pending merge.

## Context

The owner receives curated weekly reports (commercial real estate, humanoid
robotics, AI) and wants to ask "what happened, by whom, when". Cloud tasks
will push the reports as JSON files and a homelab CronJob will post them to
the knowledge base; 24 past weeks need a one-off backfill. Re-posting a week,
or overlapping weeks, must not duplicate anything.

## Decision

1. **Company profiles are a new entity**, not the identity `Organization`
   (which is the container for teams). `companies` is keyed by a normalised
   name (case and diacritics folded, punctuation and trailing legal suffixes
   removed) with a deterministic id, so different spellings merge into one
   profile; parents link companies (`parent_id`, NULL when unset).
2. **News items are timeline events of a new kind `news`.** The events table
   has no CHECK on `kind`, so no table rebuild was needed; the kind is
   validated in the domain (`EventKind.Valid`) and MCP layers.
3. **One idempotent batch endpoint**: `POST /api/v1/feeds/import` and the MCP
   tool `kb.import_feed` take the same payload. Event ids are deterministic
   (feed, date, normalised title, or an external id), so imports are upserts
   that report created / updated / unchanged counts. Invalid items are
   reported per index; request-level problems reject the whole request.
4. **Each feed has a project** named after it (found or created through the
   existing `ProjectService`). SQL link tables `event_companies` (with role) and
   `event_projects` are the source of truth for "events of company X / of
   project Y"; the graph mirrors them (`INVOLVES {role}`, `HAPPENED_DURING`,
   `SUBSIDIARY_OF`) best-effort.
5. **Events through the outbox**: `company.created` / `company.updated` in the
   same transaction as the profile, and one `feed.imported` per import. The
   projector records `feed.imported` on the timeline ("who imported what") and
   keeps company events graph-only, so a large import does not flood the
   timeline and news items are not recorded twice.
6. **Capabilities** `kb.feeds:write`, `kb.companies:read`,
   `kb.companies:write` (covered by `kb.*`); every route is guarded and
   audited, every tool gated.
7. **Graph migration is additive**: `CREATE ... IF NOT EXISTS` and
   `ALTER TABLE ... ADD IF NOT EXISTS FROM ... TO ...` upgrade an existing
   LadybugDB in place (this also adds the `Action -> Task` pair that ADR 0006
   said required a rebuild).

## Consequences

- The cron and the backfill can re-send files freely.
- Turso writes of the timeline and projects now join the ctx transaction
  (`Store.q`), which also makes `ProjectService` writes atomic with their
  domain events.
- A new search kind `company` makes companies findable through `kb.search`.
- Known limits are listed in `docs/architecture/feeds.md` (stale links when a
  company is removed from an updated event; per-item, not per-import,
  transactions).
