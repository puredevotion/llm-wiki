// zod schemas for the shared REST contract (JSON, snake_case, RFC3339 times). Responses are parsed at
// the boundary so a backend drift fails loudly in one place instead of as a blank screen.
//
// Go may omit an optional field or send null; nulls are dropped before validation so optional keys
// are simply absent in the parsed value. The Go identity structs (Actor, Team) carry no json tags
// today and serialise as PascalCase (ID, DisplayName); normalizeKeys folds both spellings to
// snake_case so the UI keeps working whether or not the backend adds tags.
import { z } from "zod";

const time = z.iso.datetime({ offset: true });

export const TASK_STATUSES = ["inbox", "next", "waiting", "someday", "done"] as const;
export const taskStatusSchema = z.enum(TASK_STATUSES);
export type TaskStatus = z.infer<typeof taskStatusSchema>;

export const projectStatusSchema = z.enum(["active", "paused", "done"]);
export type ProjectStatus = z.infer<typeof projectStatusSchema>;

const isRecord = (v: unknown): v is Record<string, unknown> =>
  typeof v === "object" && v !== null && !Array.isArray(v);

/** Drops keys whose value is null, so `null` and absent mean the same for an optional field. */
export function stripNulls(value: unknown): unknown {
  if (!isRecord(value)) return value;
  return Object.fromEntries(Object.entries(value).filter(([, v]) => v !== null));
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
  return Object.fromEntries(Object.entries(value).map(([k, v]) => [snake(k), v]));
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
    .transform(({ display_name, ...rest }) => ({ ...rest, name: display_name })),
);
export type Actor = z.infer<typeof actorSchema>;

export const teamSchema = z.preprocess(
  (v) => stripNulls(normalizeKeys(v)),
  z.object({
    id: z.string(),
    org_id: z.string().optional(),
    name: z.string(),
    metadata: meta,
    created_at: time.optional(),
    updated_at: time.optional(),
  }),
);
export type Team = z.infer<typeof teamSchema>;

export const approvalStatusSchema = z.enum(["pending", "approved", "denied", "expired"]);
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
    related: z.array(z.object({ kind: z.string(), id: z.string(), name: z.string() })).default([]),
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
