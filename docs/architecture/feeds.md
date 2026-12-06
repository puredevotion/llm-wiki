# News feeds and company profiles

Curated weekly reports (CRE, humanoid robotics, AI, ...) are imported as
structured timeline events of kind `news`, linked to company profiles and to a
project named after the report. See ADR 0008 for the decisions.

## Interfaces

| Interface | Capability | Notes |
| --- | --- | --- |
| `POST /api/v1/feeds/import` | `kb.feeds:write` | body = payload below, max 2 MiB; 200 with result, 400 request error, 413 too large |
| `GET /api/v1/companies?q=&limit=` | `kb.companies:read` | array of companies by name; `q` matches name, aliases or normalised name; default limit 100, max 500 |
| `GET /api/v1/companies/{id}?events=` | `kb.companies:read` | `{company, parent, subsidiaries[], events[]}`; `{id}` may also be any spelling of the name; events newest first (default 50) |
| `GET /api/v1/projects/{id}/events?limit=` | `kb.timeline:read` | events linked to the project (a feed's news), newest first |
| MCP `kb.import_feed` | `kb.feeds:write` | same payload as top-level arguments; not read-only, `idempotentHint: true` |
| MCP `kb.manage_company` | `get`/`list`: `kb.companies:read`, `upsert`: `kb.companies:write` | `get {company}`, `list {query?, limit?}`, `upsert {name, country?, sector?, website?, description?, aliases?, parent?}` |
| `GET /api/v1/search?kinds=company` / `kb.search` | `kb.search:read` | new kind `company` (name, aliases, description) |

Every REST route goes through the capability guard and audit (bodies are never
stored, only query parameter shapes); every MCP tool goes through the gate.
`kb.*` covers all new capabilities, so the bootstrap grants are unchanged.
The admin namespace is not involved.

## Payload

```json
{
  "feed": "CRE Weekly",
  "window": {"start": "2026-11-30", "end": "2026-12-06"},
  "events": [
    {
      "title": "Rabobank finances Vonovia portfolio",
      "occurred_at": "2026-12-01",
      "summary": "EUR 500m green loan.",
      "category": "Financing",
      "area": "DE",
      "companies": [{"name": "Rabobank N.V.", "role": "lender"}, {"name": "Vonovia", "role": "borrower"}],
      "source_url": "https://example.com/article",
      "source_name": "FD",
      "external_id": "optional-stable-id"
    }
  ],
  "companies": [
    {"name": "Deutsche Wohnen SE", "country": "DE", "sector": "Residential", "website": "https://deutsche-wohnen.com",
     "description": "Berlin landlord", "parent": "Vonovia SE"}
  ]
}
```

JSON Schema (draft 2020-12):

```json
{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "title": "FeedPayload",
  "type": "object",
  "required": ["feed", "window"],
  "properties": {
    "feed": {"type": "string", "minLength": 1, "maxLength": 200},
    "window": {
      "type": "object",
      "required": ["start", "end"],
      "properties": {
        "start": {"type": "string", "pattern": "^\\d{4}-\\d{2}-\\d{2}$"},
        "end": {"type": "string", "pattern": "^\\d{4}-\\d{2}-\\d{2}$"}
      }
    },
    "events": {
      "type": "array",
      "maxItems": 500,
      "items": {
        "type": "object",
        "required": ["title", "occurred_at"],
        "properties": {
          "title": {"type": "string", "minLength": 1, "maxLength": 500},
          "occurred_at": {"type": "string", "description": "YYYY-MM-DD (midnight UTC) or RFC3339"},
          "summary": {"type": "string", "maxLength": 10000},
          "category": {"type": "string", "maxLength": 100},
          "area": {"type": "string", "maxLength": 100},
          "companies": {
            "type": "array",
            "maxItems": 50,
            "items": {
              "type": "object",
              "required": ["name"],
              "properties": {
                "name": {"type": "string", "minLength": 1, "maxLength": 200},
                "role": {"type": "string", "maxLength": 100}
              }
            }
          },
          "source_url": {"type": "string", "maxLength": 2000, "pattern": "^https?://"},
          "source_name": {"type": "string", "maxLength": 200},
          "external_id": {"type": "string", "maxLength": 200}
        }
      }
    },
    "companies": {
      "type": "array",
      "maxItems": 1000,
      "items": {
        "type": "object",
        "required": ["name"],
        "properties": {
          "name": {"type": "string", "minLength": 1, "maxLength": 200},
          "country": {"type": "string", "maxLength": 100},
          "sector": {"type": "string", "maxLength": 100},
          "website": {"type": "string", "maxLength": 500, "pattern": "^https?://"},
          "description": {"type": "string", "maxLength": 4000},
          "parent": {"type": "string", "maxLength": 200}
        }
      }
    }
  }
}
```

REST ignores unknown fields but refuses (400) any key, at any depth, that
looks like a credential (`token`, `secret`, `password`, `authorization`,
`api_key`, `credential`). MCP refuses undeclared properties at any depth
through the tool's input schema.

## Result

```json
{"created_events": 2, "updated_events": 0, "unchanged_events": 0,
 "created_companies": 5, "updated_companies": 0, "project_id": "proj_feed_...",
 "errors": [{"item": "event", "index": 3, "message": "title is required"}]}
```

Company counts are per distinct profile and include bare profiles created for
parents and for companies only named in events; a profile created in this
import is not also counted as updated.

## Validation

- Request-level (400, nothing imported): missing or too long `feed`; `window`
  dates not `YYYY-MM-DD` or `end` before `start`; more than 500 events or 1000
  companies; credential-looking keys; malformed JSON.
- Item-level (reported in `errors`, the rest continues): missing title, bad
  `occurred_at`, field over its length cap, non-http(s) URL, company without a
  name, more than 50 companies on one event, or a store failure for that item.

## Idempotency and identifiers

- Project: found by the deterministic id `proj_feed_` + sha256-16 of the
  normalised feed name, else an existing project with the same name
  (case-insensitive, among the newest 500), else created (`status active`,
  description `Imported news feed`).
- Company: `co_` + first 16 hex of sha256(normalised name). Normalisation
  lower-cases, folds diacritics, removes dots and apostrophes, turns other
  punctuation into spaces and drops trailing legal suffixes (plc, ag, nv, sa,
  bv, ltd, limited, inc, incorporated, gmbh, llc, se, co, corp, corporation,
  group, kgaa). "Rabobank" and "Rabobank N.V." are one profile; the first
  spelling stays the display name, later ones become aliases.
- Within one payload, entries of `companies` that normalise to the same name
  are folded into one upsert first (payload order, later non-empty fields
  win, other spellings become aliases), so a file whose spellings disagree
  still re-imports as unchanged. Errors are reported at the entry's index.
- Profile merge: non-empty incoming fields replace stored ones, empty ones
  never clobber; aliases are unioned case-insensitively; metadata is merged
  key-wise; a company is never its own parent. Unchanged upserts write nothing
  and emit no event.
- Event: `evt_` + first 16 hex of sha256 of
  `normalise(feed) | YYYY-MM-DD (UTC) | normalise(title)`, or of
  `ext | normalise(feed) | external_id` when `external_id` is given (then the
  date and title may change without creating a new event). `normalise` is
  lower case, folded diacritics, letter/digit runs joined by single spaces.
- An existing event with identical title, body, time and metadata is
  `unchanged` (nothing written); otherwise it is `updated` in place
  (`recorded_at` kept). Re-importing the same or overlapping weeks never
  duplicates.

## Stored shape

- Timeline event: `kind news`, `title`, `body` = summary, `occurred_at`,
  metadata `{category, area, source_url, source_name, feed, project_id,
  companies: [{id, name, role}], external_id?}`.
- SQL links (`000009_companies_news.sql`): `event_companies(event_id,
  company_id, role, occurred_at)` and `event_projects(event_id, project_id,
  occurred_at)`; `companies.parent_id` is NULL when unset.
- Graph (best-effort, rebuilt by re-importing): `Company` nodes,
  `Company-[SUBSIDIARY_OF]->Company`, `Event-[HAPPENED_DURING]->Project`,
  `Event-[INVOLVES {role}]->Company`. `Migrate` adds these to an existing
  graph in place (`IF NOT EXISTS` on node/rel tables, rel pairs and the `role`
  property).
- Domain events (outbox, same transaction as the row): `company.created`,
  `company.updated` (graph only: `Action-[ON]->Company`), and one
  `feed.imported` per import with the counts (timeline log entry "X imported
  feed ... (n new, m updated events)" and `Action-[ON]->Project`). Imported
  news events are timeline rows themselves and are not projected again.

## Known limits

- When an event is updated and a company is removed from it, the old
  event-company link stays (the link port has no delete); the event metadata
  is authoritative.
- Imports are not one transaction: each company and each event is its own
  unit, so a crash mid-import leaves the earlier items imported; re-running
  the import completes it.
- The sync log entry (`op_evt_<id>`) is written after the event, best-effort.
