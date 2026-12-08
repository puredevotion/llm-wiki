// Pure task logic: grouping into GTD columns, move planning, filters and pointer geometry. The board
// (drag with @use-gesture, keyboard and menu moves) and the list view share it, and none of it
// touches the DOM, so it is unit-tested directly.
import { TASK_STATUSES, type Task, type TaskStatus } from "./schemas";

export type Columns = Record<TaskStatus, Task[]>;

export const STATUS_LABEL: Record<TaskStatus, string> = {
  inbox: "Inbox",
  next: "To do",
  in_progress: "In progress",
  waiting: "Waiting",
  someday: "Someday",
  done: "Done",
};

/** Tasks per status, each column ordered by position (ties by creation time). */
export function groupByStatus(tasks: readonly Task[]): Columns {
  const columns: Columns = {
    inbox: [],
    next: [],
    in_progress: [],
    waiting: [],
    someday: [],
    done: [],
  };
  for (const task of tasks) columns[task.status].push(task);
  for (const status of TASK_STATUSES) {
    columns[status].sort(
      (a, b) => a.position - b.position || a.created_at.localeCompare(b.created_at),
    );
  }
  return columns;
}

export interface MovePlan {
  status: TaskStatus;
  position: number;
}

const EMPTY_COLUMN_POSITION = 1000;

/** The status and fractional position that put `taskId` at `index` of column `status`. */
export function planMove(
  tasks: readonly Task[],
  taskId: string,
  status: TaskStatus,
  index: number,
): MovePlan {
  const task = tasks.find((t) => t.id === taskId);
  if (!task) throw new Error(`unknown task: ${taskId}`);
  const column = groupByStatus(tasks.filter((t) => t.id !== taskId))[status];
  const at = Math.max(0, Math.min(index, column.length));
  if (task.status === status) {
    // Already where it was asked to go: keep its position so the move is a true no-op.
    const held = column.findIndex(
      (t) =>
        t.position > task.position ||
        (t.position === task.position && t.created_at > task.created_at),
    );
    if ((held === -1 ? column.length : held) === at) return { status, position: task.position };
  }
  const before = column[at - 1]?.position;
  const after = column[at]?.position;
  if (before === undefined && after === undefined)
    return { status, position: EMPTY_COLUMN_POSITION };
  if (before === undefined) return { status, position: (after ?? 0) - 1 };
  if (after === undefined) return { status, position: before + 1 };
  return { status, position: (before + after) / 2 };
}

/** An immutable copy of `tasks` with one task moved; done stamps completed_at, leaving clears it. */
export function applyMove(
  tasks: readonly Task[],
  taskId: string,
  plan: MovePlan,
  now: Date = new Date(),
): Task[] {
  return tasks.map((task) => {
    if (task.id !== taskId) return task;
    const { completed_at: _previous, ...rest } = task;
    const moved: Task = {
      ...rest,
      status: plan.status,
      position: plan.position,
      updated_at: now.toISOString(),
    };
    return plan.status === "done" ? { ...moved, completed_at: now.toISOString() } : moved;
  });
}

/** The column left (-1) or right (1) of `status`, if any: the keyboard's move. */
export function neighbourStatus(status: TaskStatus, step: -1 | 1): TaskStatus | undefined {
  return TASK_STATUSES[TASK_STATUSES.indexOf(status) + step];
}

export type DueBucket = "none" | "overdue" | "today" | "week" | "later";
export type DueFilter = DueBucket | "any";

const startOfDay = (d: Date): number =>
  new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();
const DAY = 86_400_000;

export function dueBucket(due: string | undefined, now: Date): DueBucket {
  if (due === undefined) return "none";
  const t = new Date(due).getTime();
  const today = startOfDay(now);
  if (t < today) return "overdue";
  if (t < today + DAY) return "today";
  if (t < today + 7 * DAY) return "week";
  return "later";
}

export interface TaskFilters {
  project?: string | undefined;
  person?: string | undefined;
  context?: string | undefined;
  due?: DueFilter | undefined;
}

export function filterTasks(tasks: readonly Task[], filters: TaskFilters, now: Date): Task[] {
  const { project, person, context, due } = filters;
  return tasks.filter((task) => {
    if (project && task.project_id !== project) return false;
    if (person && task.assignee_actor_id !== person && task.waiting_on_actor_id !== person)
      return false;
    if (context && task.context !== context) return false;
    if (due && due !== "any") {
      // A finished task is never overdue or due soon.
      const bucket = task.status === "done" ? "none" : dueBucket(task.due_at, now);
      if (bucket !== due) return false;
    }
    return true;
  });
}

/** Distinct contexts in use, sorted, for the filter's options. */
export function taskContexts(tasks: readonly Task[]): string[] {
  return [...new Set(tasks.flatMap((t) => (t.context ? [t.context] : [])))].toSorted();
}

export interface ColumnRect {
  status: TaskStatus;
  left: number;
  right: number;
  top: number;
  bottom: number;
}

/** The column under a pointer; between or outside columns it snaps to the horizontally nearest. */
export function columnAtPoint(
  rects: readonly ColumnRect[],
  x: number,
  _y: number,
): TaskStatus | undefined {
  let best: ColumnRect | undefined;
  let bestDistance = Number.POSITIVE_INFINITY;
  for (const rect of rects) {
    const distance = x < rect.left ? rect.left - x : x > rect.right ? x - rect.right : 0;
    if (distance < bestDistance) {
      best = rect;
      bestDistance = distance;
    }
  }
  return best?.status;
}

/** The insert index in a column for a pointer at `y`, from its cards' midpoints. */
export function indexAtY(cards: readonly { top: number; bottom: number }[], y: number): number {
  const at = cards.findIndex((card) => y < (card.top + card.bottom) / 2);
  return at === -1 ? cards.length : at;
}
