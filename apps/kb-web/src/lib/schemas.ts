// zod schemas for the shared REST contract (JSON, snake_case, RFC3339 times). Responses are parsed at
// the boundary so a backend drift fails loudly in one place instead of as a blank screen.
//
// Go may omit an optional field or send null; nulls are dropped before validation so optional keys
// are simply absent in the parsed value. The Go identity structs (Actor, Team) carry no json tags
// today and serialise as PascalCase (ID, DisplayName); normalizeKeys folds both spellings to
// snake_case so the UI keeps working whether or not the backend adds tags.
import { z } from "zod";

const time = z.iso.datetime({ offset: true });

// `next` is stored as such and shown as "To do". Board order: Inbox, To do, In progress, Waiting,
// Someday, Done.
export const TASK_STATUSES = [
  "inbox",
  "next",
  "in_progress",
  "waiting",
  "someday",
  "done",
] as const;
export const taskStatusSchema = z.enum(TASK_STATUSES);
export type TaskStatus = z.infer<typeof taskStatusSchema>;

export const projectStatusSchema = z.enum(["active", "paused", "done"]);
export type ProjectStatus = z.infer<typeof projectStatusSchema>;

const isRecord = (v: unknown): v is Record<string, unknown> =>
  typeof v === "object" && v !== null && !Array.isArray(v);

/** Drops keys whose value is null, so `null` and absent mean the same for an optional field. */
export function stripNulls(value: unknown): unknown {
  if (!isRecord(value)) return value;
  return Object.fromEntries(
    Object.entries(value).filter(([, v]) => v !== null),
  );
}

function snake(key: string): string {
  return key
    .replace(/([a-z0-9])([A-Z])/g, "$1_$2")
    .replace(/([A-Z]+)([A-Z][a-z])/g, "$1_$2")
    .toLowerCase();
}

/** Folds PascalCase / camelCase keys of a flat object to snake_case; leaves other values alone. */
export function normalizeKeys(value: unknown): unknown {
  if (!isRecord(value)) return value;
  return Object.fromEntries(
    Object.entries(value).map(([k, v]) => [snake(k), v]),
  );
}

const meta = z.record(z.string(), z.unknown()).default({});

export const projectSchema = z.preprocess(
  stripNulls,
  z.object({
    id: z.string(),
    name: z.string(),
    status: projectStatusSchema,
    description: z.string().default(""),
    metadata: meta,
    created_at: time,
    updated_at: time,
  }),
);
export type Project = z.infer<typeof projectSchema>;

export const taskSchema = z.preprocess(
  stripNulls,
  z.object({
    id: z.string(),
    title: z.string(),
    notes: z.string().default(""),
    status: taskStatusSchema,
    project_id: z.string().optional(),
    assignee_actor_id: z.string().optional(),
    waiting_on_actor_id: z.string().optional(),
    context: z.string().optional(),
    due_at: time.optional(),
    scheduled_at: time.optional(),
    completed_at: time.optional(),
    position: z.number(),
    created_at: time,
    updated_at: time,
  }),
);
export type Task = z.infer<typeof taskSchema>;

const count = z.number().int().nonnegative();
export const overviewSchema = z.object({
  counts: z.object({
    inbox: count,
    next: count,
    in_progress: count.default(0),
    waiting: count,
    someday: count,
    done: count,
    projects: count,
    people: count,
  }),
  pending_approvals: count,
  overdue_tasks: count,
  due_today: count,
  inbox_count: count,
});
export type Overview = z.infer<typeof overviewSchema>;

export const actorSchema = z.preprocess(
  (v) => stripNulls(normalizeKeys(v)),
  z
    .object({
      id: z.string(),
      kind: z.string().default("person"),
      display_name: z.string(),
      metadata: meta,
      created_at: time.optional(),
    })
    .transform(({ display_name, ...rest }) => ({
      ...rest,
      name: display_name,
    })),
);
export type Actor = z.infer<typeof actorSchema>;

export const teamSchema = z.preprocess(
  (v) => stripNulls(normalizeKeys(v)),
  z.object({
    id: z.string(),
    org_id: z.string().optional(),
    name: z.string(),
    /** Actor ids of the team's members; absent on an older backend. */
    members: z.array(z.string()).default([]),
    metadata: meta,
    created_at: time.optional(),
    updated_at: time.optional(),
  }),
);
export type Team = z.infer<typeof teamSchema>;

export const approvalStatusSchema = z.enum([
  "pending",
  "approved",
  "denied",
  "expired",
]);
export type ApprovalStatus = z.infer<typeof approvalStatusSchema>;

export const approvalSchema = z.preprocess(
  stripNulls,
  z.object({
    id: z.string(),
    agent_id: z.string(),
    tool: z.string(),
    capability: z.string(),
    args: z.unknown().optional(),
    status: approvalStatusSchema,
    created_at: time,
    expires_at: time,
    decided_by: z.string().optional(),
    decided_at: time.optional(),
    result_status: z.string().optional(),
  }),
);
export type Approval = z.infer<typeof approvalSchema>;

export const CONNECTOR_STATUSES = [
  "not_configured",
  "configured",
  "ok",
  "error",
  "unavailable",
] as const;
export const connectorStatusSchema = z.enum(CONNECTOR_STATUSES);
export type ConnectorStatus = z.infer<typeof connectorStatusSchema>;

export const connectorFieldSchema = z.preprocess(
  stripNulls,
  z.object({
    key: z.string(),
    label: z.string(),
    type: z.enum(["text", "password", "textarea"]),
    secret: z.boolean().default(false),
    required: z.boolean().default(false),
    help: z.string().optional(),
  }),
);
export type ConnectorField = z.infer<typeof connectorFieldSchema>;

/** A configurable account integration. `config` holds non-secret values only; secrets never come back. */
export const connectorSchema = z.preprocess(
  stripNulls,
  z.object({
    kind: z.string(),
    label: z.string(),
    description: z.string().default(""),
    status: connectorStatusSchema,
    updatable: z.boolean().default(true),
    config: z.record(z.string(), z.string()).default({}),
    fields: z.array(connectorFieldSchema).default([]),
    configured_secrets: z.array(z.string()).default([]),
    last_checked_at: time.optional(),
    last_error: z.string().optional(),
  }),
);
export type Connector = z.infer<typeof connectorSchema>;

export const connectorTestSchema = z.object({
  ok: z.boolean(),
  message: z.string().default(""),
});
export type ConnectorTestResult = z.infer<typeof connectorTestSchema>;

/** WhatsApp bridge pairing state (GET /connectors/whatsapp/qr). The QR is a credential while valid. */
export const whatsappPairingSchema = z.preprocess(
  stripNulls,
  z.object({
    state: z.string(),
    number: z.string().optional(),
    qr: z.string().optional(),
    png: z.string().optional(),
  }),
);
export type WhatsAppPairing = z.infer<typeof whatsappPairingSchema>;

/** A Home Assistant sync item deleted on one side, waiting for the owner. */
export const haSyncMarkSchema = z.preprocess(
  stripNulls,
  z.object({
    kind: z.enum(["task", "event"]),
    kb_id: z.string(),
    ha_entity: z.string(),
    ha_uid: z.string(),
    state: z.string(),
    note: z.string().default(""),
    title: z.string().default(""),
    last_synced_at: time,
  }),
);
export type HASyncMark = z.infer<typeof haSyncMarkSchema>;

export const activitySchema = z.preprocess(
  stripNulls,
  z.object({
    id: z.string(),
    type: z.string(),
    actor_id: z.string(),
    actor_name: z.string(),
    subject_kind: z.string(),
    subject_id: z.string(),
    occurred_at: time,
    request_id: z.string(),
    summary: z.string(),
    related: z
      .array(z.object({ kind: z.string(), id: z.string(), name: z.string() }))
      .default([]),
  }),
);
export type ActivityEntry = z.infer<typeof activitySchema>;

/** A JSON array that Go may send as null (a nil slice). */
export const list = <T extends z.ZodType>(item: T) =>
  z
    .array(item)
    .nullish()
    .transform((v) => v ?? []);

export const decisionSchema = z.enum(["approve", "deny"]);
export type Decision = z.infer<typeof decisionSchema>;

// Companies and timeline events (news feed import). Company profile fields may be "" and aliases
// may be [] or null; metadata is free-form per event kind, so news metadata is read leniently.

export const companySchema = z.preprocess(
  stripNulls,
  z.object({
    id: z.string(),
    name: z.string(),
    normalized_name: z.string().default(""),
    country: z.string().default(""),
    sector: z.string().default(""),
    website: z.string().default(""),
    description: z.string().default(""),
    aliases: list(z.string()),
    parent_id: z.string().optional(),
    metadata: meta,
    created_at: time,
    updated_at: time,
  }),
);
export type Company = z.infer<typeof companySchema>;

export const EVENT_KINDS = [
  "meeting",
  "milestone",
  "task",
  "decision",
  "log",
  "news",
] as const;
export type EventKind = (typeof EVENT_KINDS)[number];

/** A timeline event. `kind` stays a string so a new backend kind does not blank the screen. */
export const eventSchema = z.preprocess(
  stripNulls,
  z.object({
    id: z.string(),
    kind: z.string(),
    title: z.string(),
    body: z.string().default(""),
    occurred_at: time.optional(),
    starts_at: time.optional(),
    ends_at: time.optional(),
    recorded_at: time,
    created_by: z.string().default(""),
    metadata: meta,
  }),
);
export type TimelineEvent = z.infer<typeof eventSchema>;

export const companyProfileSchema = z.preprocess(
  stripNulls,
  z.object({
    company: companySchema,
    parent: companySchema.optional(),
    subsidiaries: list(companySchema),
    events: list(eventSchema),
  }),
);
export type CompanyProfile = z.infer<typeof companyProfileSchema>;

export interface NewsCompany {
  id: string;
  name: string;
  role: string;
}

export interface NewsMeta {
  category: string;
  area: string;
  source_url: string;
  source_name: string;
  feed: string;
  project_id: string;
  companies: NewsCompany[];
}

const text = (v: unknown): string => (typeof v === "string" ? v : "");

/** The news fields of an event's metadata; anything missing or of the wrong type reads as "". */
export function newsMeta(event: TimelineEvent): NewsMeta {
  const m = event.metadata;
  const raw: unknown = m["companies"];
  const companies = (Array.isArray(raw) ? raw : []).flatMap(
    (c: unknown): NewsCompany[] => {
      if (!isRecord(c)) return [];
      const id = text(c["id"]);
      if (id === "") return [];
      return [{ id, name: text(c["name"]) || id, role: text(c["role"]) }];
    },
  );
  return {
    category: text(m["category"]),
    area: text(m["area"]),
    source_url: text(m["source_url"]),
    source_name: text(m["source_name"]),
    feed: text(m["feed"]),
    project_id: text(m["project_id"]),
    companies,
  };
}

/** True when an event's date is a plan, not a confirmed fact (metadata.date_status). */
export function isTentative(event: Pick<TimelineEvent, "metadata">): boolean {
  return event.metadata["date_status"] === "tentative";
}

/** When an event happened, for display and ordering. */
export function eventDate(
  event: Pick<TimelineEvent, "occurred_at" | "starts_at" | "recorded_at">,
): string {
  return event.occurred_at ?? event.starts_at ?? event.recorded_at;
}

/** An external URL that is safe to put in an href (http or https only), normalised. */
export function safeHref(url: string | undefined): string | undefined {
  if (!url) return undefined;
  try {
    const u = new URL(url);
    return u.protocol === "http:" || u.protocol === "https:"
      ? u.href
      : undefined;
  } catch {
    return undefined;
  }
}
