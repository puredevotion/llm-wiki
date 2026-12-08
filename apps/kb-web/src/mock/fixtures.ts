// Seed data for the mock backend (VITE_API_MOCK=1, unit tests and the Playwright e2e). Dates are
// relative to `now` so "overdue" and "due today" always exist, whenever the app is opened.
import type {
  ActivityEntry,
  Actor,
  Approval,
  Company,
  Connector,
  Project,
  Task,
  Team,
  TimelineEvent,
} from "../lib/schemas";
import { seedNews } from "./newsFixtures";

export interface Fixtures {
  projects: Project[];
  tasks: Task[];
  actors: Actor[];
  teams: Team[];
  approvals: Approval[];
  activity: ActivityEntry[];
  companies: Company[];
  events: TimelineEvent[];
  connectors: Connector[];
}

const HOUR = 3_600_000;
const DAY = 24 * HOUR;

export function seedFixtures(now: Date): Fixtures {
  const at = (offsetMs: number): string =>
    new Date(now.getTime() + offsetMs).toISOString();
  const created = at(-30 * DAY);

  const actors: Actor[] = [
    {
      id: "actor-ada",
      kind: "person",
      name: "Ada Lovelace",
      metadata: {},
      created_at: created,
    },
    {
      id: "actor-grace",
      kind: "person",
      name: "Grace Hopper",
      metadata: {},
      created_at: created,
    },
    {
      id: "actor-claude",
      kind: "agent",
      name: "Claude Code",
      metadata: {},
      created_at: created,
    },
    {
      id: "actor_tel_31611111111",
      kind: "person",
      name: "+31611111111",
      metadata: {
        number: "+31611111111",
        first_seen: at(-2 * HOUR),
        circle: "",
      },
      created_at: at(-2 * HOUR),
    },
    {
      id: "actor_tel_31622222222",
      kind: "person",
      name: "Sanne",
      metadata: {
        number: "+31622222222",
        first_seen: at(-5 * HOUR),
        circle: "",
      },
      created_at: at(-5 * HOUR),
    },
  ];
  const teams: Team[] = [
    {
      id: "team-platform",
      org_id: "org-home",
      name: "Platform",
      members: ["actor-ada"],
      metadata: {},
      created_at: created,
      updated_at: created,
    },
  ];

  const project = (
    id: string,
    name: string,
    status: Project["status"],
    description: string,
  ): Project => ({
    id,
    name,
    status,
    description,
    metadata: {},
    created_at: created,
    updated_at: at(-DAY),
  });
  const projects: Project[] = [
    project(
      "proj-homelab",
      "Homelab migration",
      "active",
      "Move services to the new rack and document the network.",
    ),
    project(
      "proj-wiki",
      "Knowledge base",
      "active",
      "Phase 1.5: web UI, tasks and projects.",
    ),
    project("proj-garden", "Garden", "paused", "Spring planting plan."),
  ];

  let position = 0;
  const task = (
    id: string,
    title: string,
    status: Task["status"],
    extra: Partial<Task> = {},
  ): Task => {
    position += 10;
    const base: Task = {
      id,
      title,
      notes: "",
      status,
      position,
      created_at: at(-10 * DAY),
      updated_at: at(-DAY),
    };
    return { ...base, ...extra };
  };
  const tasks: Task[] = [
    task("task-1", "Triage inbox notes from the weekend", "inbox"),
    task("task-2", "Look into passkeys for the web UI", "inbox", {
      project_id: "proj-wiki",
      context: "@computer",
    }),
    task("task-3", "Write the VLAN plan", "next", {
      project_id: "proj-homelab",
      assignee_actor_id: "actor-ada",
      context: "@computer",
      due_at: at(-2 * DAY),
    }),
    task("task-4", "Order patch cables", "next", {
      project_id: "proj-homelab",
      assignee_actor_id: "actor-grace",
      context: "@errands",
      due_at: at(2 * HOUR),
    }),
    task("task-5", "Review the task REST contract", "next", {
      project_id: "proj-wiki",
      assignee_actor_id: "actor-claude",
      context: "@computer",
      due_at: at(3 * DAY),
    }),
    task("task-10", "Draft the rack layout", "in_progress", {
      context: "@desk",
    }),
    task("task-6", "Vendor reply on rack rails", "waiting", {
      project_id: "proj-homelab",
      waiting_on_actor_id: "actor-grace",
      context: "@phone",
    }),
    task("task-7", "Learn about GTD weekly review", "someday"),
    task("task-8", "Pick seeds for spring", "someday", {
      project_id: "proj-garden",
      context: "@home",
    }),
    task("task-9", "Set up the install prompt", "done", {
      project_id: "proj-wiki",
      assignee_actor_id: "actor-ada",
      completed_at: at(-DAY),
    }),
  ];

  const approvals: Approval[] = [
    {
      id: "appr-1",
      agent_id: "actor-claude",
      tool: "gmail.send",
      capability: "gmail.send",
      args: {
        action: "send",
        to: ["landlord@example.com"],
        subject: "Rack delivery window",
        body: "Hi,\nCan we move the rack delivery to Friday?",
      },
      status: "pending",
      created_at: at(-HOUR),
      expires_at: at(23 * HOUR),
    },
    {
      id: "appr-2",
      agent_id: "actor-claude",
      tool: "whatsapp.send",
      capability: "whatsapp.send",
      args: { action: "send", to: "+31000000000", text: "Running late" },
      status: "approved",
      created_at: at(-2 * DAY),
      expires_at: at(-DAY),
      decided_by: "actor-ada",
      decided_at: at(-2 * DAY + HOUR),
    },
    {
      id: "appr-3",
      agent_id: "actor-claude",
      tool: "kb.signal",
      capability: "signal.send",
      args: {
        action: "send",
        recipients: ["+31000000001", "+31000000002"],
        text: "Dinner at 7?",
      },
      status: "denied",
      created_at: at(-3 * DAY),
      expires_at: at(-2 * DAY),
      decided_by: "actor-ada",
      decided_at: at(-3 * DAY + HOUR),
    },
  ];

  const event = (
    id: string,
    type: string,
    actor: Actor,
    kind: string,
    subjectId: string,
    summary: string,
    ago: number,
    related: ActivityEntry["related"] = [],
  ): ActivityEntry => ({
    id,
    type,
    actor_id: actor.id,
    actor_name: actor.name,
    subject_kind: kind,
    subject_id: subjectId,
    occurred_at: at(-ago),
    request_id: `req-${id}`,
    summary,
    related,
  });
  const [ada, grace, claude] = actors;
  if (!ada || !grace || !claude) throw new Error("fixtures: actors missing");
  const activity: ActivityEntry[] = [
    event(
      "ev-1",
      "task.completed",
      ada,
      "task",
      "task-9",
      "Completed 'Set up the install prompt'",
      3 * HOUR,
      [{ kind: "project", id: "proj-wiki", name: "Knowledge base" }],
    ),
    event(
      "ev-2",
      "task.created",
      claude,
      "task",
      "task-5",
      "Created 'Review the task REST contract'",
      5 * HOUR,
      [{ kind: "project", id: "proj-wiki", name: "Knowledge base" }],
    ),
    event(
      "ev-3",
      "approval.requested",
      claude,
      "approval",
      "appr-1",
      "Requested approval for gmail.send",
      HOUR,
    ),
    event(
      "ev-4",
      "task.moved",
      grace,
      "task",
      "task-6",
      "Moved 'Vendor reply on rack rails' to Waiting",
      DAY,
      [{ kind: "project", id: "proj-homelab", name: "Homelab migration" }],
    ),
  ];

  // Human events on a project's timeline (a series of sessions). Links live in metadata here;
  // the backend keeps them in link tables.
  const session = (
    id: string,
    n: number,
    title: string,
    body: string,
    ahead: number,
    extra: Record<string, unknown> = {},
  ): TimelineEvent => ({
    id,
    kind: "meeting",
    title,
    body,
    starts_at: at(ahead),
    recorded_at: at(-DAY),
    created_by: "actor-ada",
    metadata: {
      project_id: "proj-wiki",
      actor_ids: ["actor-ada"],
      session: n,
      ...extra,
    },
  });
  const sessions: TimelineEvent[] = [
    session(
      "evt-s2",
      2,
      "Session 2: specs",
      "Spec quality.\nBring a draft spec.",
      14 * DAY,
      {
        date_status: "tentative",
      },
    ),
    session(
      "evt-s1",
      1,
      "Session 1: kick-off",
      "Goals and ground rules.\nAgreed the cadence.",
      2 * DAY,
    ),
  ];

  const news = seedNews(now);
  return {
    projects: [...projects, news.project],
    tasks,
    actors,
    teams,
    approvals,
    activity: [...activity, ...news.activity],
    companies: news.companies,
    events: [...news.events, ...sessions],
    connectors: seedConnectors(now),
  };
}

function seedConnectors(now: Date): Connector[] {
  const checked = new Date(now.getTime() - 3_600_000).toISOString();
  return [
    {
      kind: "gmail",
      label: "Gmail",
      description: "Read and send mail over IMAP and SMTP.",
      status: "ok",
      updatable: true,
      config: { address: "me@example.com" },
      fields: [
        {
          key: "address",
          label: "Address",
          type: "text",
          secret: false,
          required: true,
        },
        {
          key: "app_password",
          label: "App password",
          type: "password",
          secret: true,
          required: true,
          help: "A Google app password, not your account password.",
        },
      ],
      configured_secrets: ["app_password"],
      last_checked_at: checked,
    },
    {
      kind: "gcalendar",
      label: "Google Calendar",
      description: "Service-account access to a calendar.",
      status: "configured",
      updatable: true,
      config: { calendar_id: "primary" },
      fields: [
        {
          key: "calendar_id",
          label: "Calendar ID",
          type: "text",
          secret: false,
          required: true,
        },
        {
          key: "service_account_json",
          label: "Service account JSON",
          type: "textarea",
          secret: true,
          required: true,
        },
      ],
      configured_secrets: ["service_account_json"],
    },
    {
      kind: "homeassistant",
      label: "Home Assistant",
      description: "REST access to your Home Assistant.",
      status: "error",
      updatable: true,
      config: { url: "http://homeassistant.local:8123" },
      fields: [
        {
          key: "url",
          label: "URL",
          type: "text",
          secret: false,
          required: true,
        },
        {
          key: "token",
          label: "Long-lived token",
          type: "password",
          secret: true,
          required: true,
        },
      ],
      configured_secrets: ["token"],
      last_checked_at: checked,
      last_error: "connection refused",
    },
    {
      kind: "whatsapp",
      label: "WhatsApp",
      description: "Send and receive WhatsApp messages.",
      status: "not_configured",
      updatable: true,
      config: {},
      fields: [
        {
          key: "token",
          label: "Access token",
          type: "password",
          secret: true,
          required: true,
        },
        {
          key: "notes",
          label: "Notes",
          type: "text",
          secret: false,
          required: false,
        },
      ],
      configured_secrets: [],
    },
    {
      kind: "signal",
      label: "Signal",
      description: "Signal messaging through signal-cli.",
      status: "unavailable",
      updatable: false,
      config: {},
      fields: [],
      configured_secrets: [],
    },
  ];
}
