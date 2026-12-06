-- News feeds: company profiles and links from timeline events to companies
-- and projects. Additive only; runs once (schema_migrations).
--
-- The events table has no CHECK constraint on kind (000001), so the new
-- timeline kind "news" needs no table rebuild: it is validated in the service
-- and MCP layers like the other kinds.
--
-- companies.parent_id is NULL when unset (never an empty string) so the
-- foreign key holds. normalized_name is the dedup key (see
-- domain.NormalizeCompanyName); name keeps the first display spelling.

CREATE TABLE IF NOT EXISTS companies (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  normalized_name TEXT NOT NULL UNIQUE,
  country TEXT NOT NULL DEFAULT '',
  sector TEXT NOT NULL DEFAULT '',
  website TEXT NOT NULL DEFAULT '',
  description TEXT NOT NULL DEFAULT '',
  aliases_json TEXT NOT NULL DEFAULT '[]',
  parent_id TEXT REFERENCES companies(id),
  metadata_json TEXT NOT NULL DEFAULT '{}',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_companies_parent ON companies(parent_id);
CREATE INDEX IF NOT EXISTS idx_companies_name ON companies(name COLLATE NOCASE);

-- event -> company, with the company's role in the event (buyer, seller, ...).
CREATE TABLE IF NOT EXISTS event_companies (
  event_id TEXT NOT NULL REFERENCES events(id),
  company_id TEXT NOT NULL REFERENCES companies(id),
  role TEXT NOT NULL DEFAULT '',
  occurred_at TEXT NOT NULL,
  PRIMARY KEY (event_id, company_id)
);

CREATE INDEX IF NOT EXISTS idx_event_companies_company ON event_companies(company_id, occurred_at);

-- event -> project (a news event belongs to the project named after its feed).
CREATE TABLE IF NOT EXISTS event_projects (
  event_id TEXT NOT NULL REFERENCES events(id),
  project_id TEXT NOT NULL REFERENCES projects(id),
  occurred_at TEXT NOT NULL,
  PRIMARY KEY (event_id, project_id)
);

CREATE INDEX IF NOT EXISTS idx_event_projects_project ON event_projects(project_id, occurred_at);
