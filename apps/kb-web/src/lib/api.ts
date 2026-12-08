// The REST client for /api/v1 (bearer auth, JSON, snake_case). Every response is parsed with the
// zod schemas of the shared contract. The fetch implementation is injected so the same client runs
// against the real backend, a test double or the in-browser mock (src/mock).
import { z } from "zod";
import { VERIFY_HEADER } from "./swCache";
import {
  activitySchema,
  actorSchema,
  approvalSchema,
  companyProfileSchema,
  companySchema,
  connectorSchema,
  connectorTestSchema,
  haSyncMarkSchema,
  whatsappPairingSchema,
  eventSchema,
  list,
  overviewSchema,
  projectSchema,
  taskSchema,
  teamSchema,
  type ActivityEntry,
  type Actor,
  type Approval,
  type ApprovalStatus,
  type Company,
  type CompanyProfile,
  type Connector,
  type ConnectorTestResult,
  type HASyncMark,
  type WhatsAppPairing,
  type Decision,
  type Overview,
  type Project,
  type ProjectStatus,
  type Task,
  type TaskStatus,
  type Team,
  type TimelineEvent,
} from "./schemas";

export class ApiError extends Error {
  readonly status: number;
  constructor(status: number, message: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
  }
}

export type Principal = "human" | "machine" | "unknown";

export interface ApiOptions {
  baseUrl: string;
  getToken: () => string | undefined;
  fetch: typeof fetch;
  /** Called on a 401 so the shell can drop the token and show the token screen. */
  onUnauthorized?: () => void;
}

export interface TaskQuery {
  status?: TaskStatus;
  project_id?: string;
  assignee?: string;
  due_before?: string;
}

export interface ActivityQuery {
  entity?: string;
  actor?: string;
  from?: string;
  to?: string;
  limit?: number;
}

export interface CompanyQuery {
  q?: string;
  limit?: number;
}

export interface NewTask {
  title: string;
  notes?: string;
  status?: TaskStatus;
  project_id?: string;
  assignee_actor_id?: string;
  waiting_on_actor_id?: string;
  context?: string;
  due_at?: string;
}

export type TaskPatch = Partial<Omit<Task, "id" | "created_at" | "updated_at">>;

export interface NewProject {
  name: string;
  description?: string;
  status?: ProjectStatus;
}

function query(params: Record<string, string | number | undefined>): string {
  const q = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) if (v !== undefined && v !== "") q.set(k, String(v));
  const s = q.toString();
  return s === "" ? "" : `?${s}`;
}

/** How a marked Home Assistant sync item is settled. */
export type HASyncResolve = "recreate" | "unlink" | "complete";

export function createApi(options: ApiOptions) {
  async function request<T>(
    method: string,
    path: string,
    schema: z.ZodType<T>,
    body?: unknown,
    explicitToken?: string,
    extraHeaders?: Record<string, string>,
  ): Promise<T> {
    const token = explicitToken ?? options.getToken();
    const headers: Record<string, string> = { Accept: "application/json", ...extraHeaders };
    if (token) headers["Authorization"] = `Bearer ${token}`;
    if (body !== undefined) headers["Content-Type"] = "application/json";
    let response: Response;
    try {
      response = await options.fetch(`${options.baseUrl}/api/v1${path}`, {
        method,
        headers,
        ...(body === undefined ? {} : { body: JSON.stringify(body) }),
      });
    } catch {
      throw new ApiError(0, "Cannot reach the knowledge base");
    }
    // An explicit token is being tried out (sign-in): its rejection must not sign anyone out.
    if (response.status === 401 && explicitToken === undefined) options.onUnauthorized?.();
    if (!response.ok) {
      const text = (await response.text().catch(() => "")).trim();
      throw new ApiError(
        response.status,
        text || response.statusText || `HTTP ${String(response.status)}`,
      );
    }
    if (response.status === 204) return undefined as T;
    const parsed = schema.safeParse(await response.json().catch(() => undefined));
    if (!parsed.success) {
      throw new ApiError(
        502,
        `Unexpected response from ${path}: ${parsed.error.issues[0]?.message ?? "invalid"}`,
      );
    }
    return parsed.data;
  }

  /** A binary GET (an image), with the same auth and error handling as request; never cached. */
  async function requestBlob(path: string): Promise<Blob> {
    const token = options.getToken();
    const headers: Record<string, string> = { Accept: "image/png" };
    if (token) headers["Authorization"] = `Bearer ${token}`;
    let response: Response;
    try {
      response = await options.fetch(`${options.baseUrl}/api/v1${path}`, {
        method: "GET",
        headers,
        cache: "no-store",
      });
    } catch {
      throw new ApiError(0, "Cannot reach the knowledge base");
    }
    if (response.status === 401) options.onUnauthorized?.();
    if (!response.ok) {
      const text = (await response.text().catch(() => "")).trim();
      throw new ApiError(response.status, text || `HTTP ${String(response.status)}`);
    }
    return response.blob();
  }

  const tasks = list(taskSchema);
  const projects = list(projectSchema);

  return {
    overview: (): Promise<Overview> => request("GET", "/overview", overviewSchema),
    /** Tries a token against GET /overview without storing it or signing anyone out on a 401. */
    check: (token: string): Promise<Overview> =>
      request("GET", "/overview", overviewSchema, undefined, token, { [VERIFY_HEADER]: "1" }),
    tasks: (q: TaskQuery = {}): Promise<Task[]> =>
      request("GET", `/tasks${query({ ...q })}`, tasks),
    task: (id: string): Promise<Task> =>
      request("GET", `/tasks/${encodeURIComponent(id)}`, taskSchema),
    createTask: (input: NewTask): Promise<Task> => request("POST", "/tasks", taskSchema, input),
    updateTask: (id: string, patch: TaskPatch): Promise<Task> =>
      request("PATCH", `/tasks/${encodeURIComponent(id)}`, taskSchema, patch),
    moveTask: (id: string, status: TaskStatus, position: number): Promise<Task> =>
      request("POST", `/tasks/${encodeURIComponent(id)}/move`, taskSchema, { status, position }),
    projects: (): Promise<Project[]> => request("GET", "/projects", projects),
    project: (id: string): Promise<Project> =>
      request("GET", `/projects/${encodeURIComponent(id)}`, projectSchema),
    createProject: (input: NewProject): Promise<Project> =>
      request("POST", "/projects", projectSchema, input),
    updateProject: (id: string, patch: Partial<NewProject>): Promise<Project> =>
      request("PATCH", `/projects/${encodeURIComponent(id)}`, projectSchema, patch),
    /** Events linked to a project (sessions, meetings, decisions, news items), newest first. */
    projectEvents: (id: string, q: { limit?: number } = {}): Promise<TimelineEvent[]> =>
      request(
        "GET",
        `/projects/${encodeURIComponent(id)}/events${query({ ...q })}`,
        list(eventSchema),
      ),
    /** Events a person (or team) is linked to, newest first. */
    actorEvents: (id: string, q: { limit?: number } = {}): Promise<TimelineEvent[]> =>
      request(
        "GET",
        `/actors/${encodeURIComponent(id)}/events${query({ ...q })}`,
        list(eventSchema),
      ),
    companies: (q: CompanyQuery = {}): Promise<Company[]> =>
      request("GET", `/companies${query({ ...q })}`, list(companySchema)),
    company: (id: string): Promise<CompanyProfile> =>
      request("GET", `/companies/${encodeURIComponent(id)}`, companyProfileSchema),
    actors: (): Promise<Actor[]> => request("GET", "/actors", list(actorSchema)),
    teams: (): Promise<Team[]> => request("GET", "/teams", list(teamSchema)),
    approvals: (status?: ApprovalStatus): Promise<Approval[]> =>
      request("GET", `/approvals${query({ status })}`, list(approvalSchema)),
    decide: (id: string, decision: Decision): Promise<Approval> =>
      request("POST", `/approvals/${encodeURIComponent(id)}/decision`, approvalSchema, {
        decision,
      }),
    activity: (q: ActivityQuery = {}): Promise<ActivityEntry[]> =>
      request("GET", `/activity${query({ ...q })}`, list(activitySchema)),
    connectors: (): Promise<Connector[]> => request("GET", "/connectors", list(connectorSchema)),
    /** Saves a connector's config; secret keys are sent only when the user typed a new value. */
    saveConnector: (kind: string, config: Record<string, string>): Promise<Connector> =>
      request("PUT", `/connectors/${encodeURIComponent(kind)}`, connectorSchema, { config }),
    removeConnector: (kind: string): Promise<void> =>
      request("DELETE", `/connectors/${encodeURIComponent(kind)}`, z.undefined()),
    testConnector: (kind: string): Promise<ConnectorTestResult> =>
      request("POST", `/connectors/${encodeURIComponent(kind)}/test`, connectorTestSchema),
    /** WhatsApp pairing state and QR (human only). */
    whatsappPairing: (): Promise<WhatsAppPairing> =>
      request("GET", "/connectors/whatsapp/qr", whatsappPairingSchema),
    /** A fresh Signal device-link QR as a PNG (human only). */
    signalQR: (): Promise<Blob> => requestBlob("/connectors/signal/qr"),
    /** Home Assistant sync items deleted on one side, waiting for the owner (human only). */
    haSyncMarked: async (): Promise<HASyncMark[]> =>
      (
        await request(
          "GET",
          "/connectors/homeassistant/sync",
          z.object({ marked: z.array(haSyncMarkSchema).nullish() }),
        )
      ).marked ?? [],
    /**
     * Settles a marked sync item: recreate it on the side it was deleted from, keep it only in
     * kbase (unlink), or, for a task removed in Home Assistant, mark it done (complete).
     */
    resolveHASync: (
      kind: HASyncMark["kind"],
      kbId: string,
      resolve: HASyncResolve = "recreate",
    ): Promise<void> =>
      request("POST", "/connectors/homeassistant/sync/resolve", z.undefined(), {
        kind,
        kb_id: kbId,
        resolve,
      }),
    /**
     * Whether the token belongs to a human principal. There is no whoami route in the contract, so
     * this probes GET /agents: 200 is human; the human-only 403 ("human principal required") is
     * machine; any other failure, including a capability 403 (a human without admin.agents:manage),
     * is unknown, and the UI leaves decisions enabled because the backend is the real control.
     */
    async principal(): Promise<Principal> {
      try {
        await request("GET", "/agents", z.unknown());
        return "human";
      } catch (error) {
        return error instanceof ApiError &&
          error.status === 403 &&
          /human principal required/i.test(error.message)
          ? "machine"
          : "unknown";
      }
    },
  };
}

export type Api = ReturnType<typeof createApi>;
