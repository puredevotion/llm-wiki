// The GTD board: Inbox, Next, Waiting, Someday and Done. A card moves by (1) dragging its handle with
// @use-gesture/react, (2) the "Move to" menu on the card, or (3) the keyboard: Alt+Left/Right moves
// it to the neighbouring column, Alt+Up/Down reorders it inside its column. All three go through
// the same move(id, status, index) so the optimistic update, the POST and the rollback are shared.
import { useDrag } from "@use-gesture/react";
import { useRef, useState } from "react";
import type { Directory } from "../../lib/directory";
import { TASK_STATUSES, type Task, type TaskStatus } from "../../lib/schemas";
import {
  STATUS_LABEL,
  columnAtPoint,
  dueBucket,
  groupByStatus,
  indexAtY,
  neighbourStatus,
  type ColumnRect,
} from "../../lib/tasks";
import { Chip, H2, Muted, Text, XStack, YStack, formatDay } from "../../ui/kit";

const END = Number.MAX_SAFE_INTEGER;

export interface BoardProps {
  tasks: readonly Task[];
  directory: Directory;
  move: (id: string, status: TaskStatus, index: number) => Promise<void>;
  now?: Date;
}

interface DragState {
  id: string;
  dx: number;
  dy: number;
  over: TaskStatus | undefined;
}

export function MoveMenu({
  task,
  move,
  onMoved,
}: {
  task: Task;
  move: BoardProps["move"];
  onMoved?: (s: TaskStatus) => void;
}): React.JSX.Element {
  return (
    <label className="kb-label">
      <select
        className="kb-select small"
        aria-label={`Move ${task.title} to`}
        value={task.status}
        onChange={(e) => {
          const status = TASK_STATUSES.find((s) => s === e.target.value);
          if (status && status !== task.status) {
            void move(task.id, status, END);
            onMoved?.(status);
          }
        }}
      >
        {TASK_STATUSES.map((s) => (
          <option key={s} value={s}>
            {STATUS_LABEL[s]}
          </option>
        ))}
      </select>
    </label>
  );
}

export function TaskMeta({
  task,
  directory,
  now,
}: {
  task: Task;
  directory: Directory;
  now: Date;
}): React.JSX.Element {
  const bucket = task.status === "done" ? "none" : dueBucket(task.due_at, now);
  return (
    <XStack gap="2" flexWrap="wrap" alignItems="center">
      {task.project_id ? <Chip tone="muted">{directory.projectName(task.project_id)}</Chip> : null}
      {task.assignee_actor_id ? (
        <Chip tone="primary">{directory.actorName(task.assignee_actor_id)}</Chip>
      ) : null}
      {task.waiting_on_actor_id ? (
        <Chip tone="secondary">waiting on {directory.actorName(task.waiting_on_actor_id)}</Chip>
      ) : null}
      {task.context ? <Chip tone="muted">{task.context}</Chip> : null}
      {task.due_at ? (
        <Chip tone={bucket === "overdue" ? "danger" : bucket === "today" ? "warning" : "muted"}>
          {bucket === "overdue" ? "Overdue · " : bucket === "today" ? "Today · " : "Due "}
          {formatDay(task.due_at)}
        </Chip>
      ) : null}
    </XStack>
  );
}

function Card({
  task,
  index,
  columnSize,
  directory,
  now,
  move,
  drag,
  onDrag,
  announce,
}: {
  task: Task;
  index: number;
  columnSize: number;
  directory: Directory;
  now: Date;
  move: BoardProps["move"];
  drag: DragState | undefined;
  onDrag: (id: string, active: boolean, dx: number, dy: number, x: number, y: number) => void;
  announce: (message: string) => void;
}): React.JSX.Element {
  const bind = useDrag(
    ({ active, movement: [dx, dy], xy: [x, y], tap }) => {
      if (tap) return;
      onDrag(task.id, active, dx, dy, x, y);
    },
    { filterTaps: true, pointer: { capture: true } },
  );
  const mine = drag?.id === task.id;
  const label = (s: TaskStatus): string => `Moved ${task.title} to ${STATUS_LABEL[s]}`;

  function onKeyDown(event: React.KeyboardEvent<HTMLElement>): void {
    if (!event.altKey || event.target !== event.currentTarget) return;
    const horizontal = event.key === "ArrowRight" ? 1 : event.key === "ArrowLeft" ? -1 : 0;
    if (horizontal !== 0) {
      const to = neighbourStatus(task.status, horizontal === 1 ? 1 : -1);
      event.preventDefault();
      if (to) {
        void move(task.id, to, END);
        announce(label(to));
      }
      return;
    }
    if (event.key === "ArrowUp" || event.key === "ArrowDown") {
      event.preventDefault();
      const to = event.key === "ArrowUp" ? index - 1 : index + 1;
      if (to >= 0 && to < columnSize) {
        void move(task.id, task.status, to);
        announce(
          `Moved ${task.title} to position ${String(to + 1)} in ${STATUS_LABEL[task.status]}`,
        );
      }
    }
  }

  return (
    // The card is focusable so Alt+arrows work without a pointer; the move menu is the visible twin.
    <li
      className="kb-task"
      data-card={task.id}
      data-dragging={mine && drag ? "true" : undefined}
      tabIndex={0}
      aria-label={`${task.title}, ${STATUS_LABEL[task.status]}. Alt plus arrow keys move it.`}
      onKeyDown={onKeyDown}
      style={
        mine && drag
          ? {
              transform: `translate(${String(drag.dx)}px, ${String(drag.dy)}px)`,
              position: "relative",
            }
          : undefined
      }
    >
      <XStack gap="2" alignItems="flex-start" justifyContent="space-between">
        <Text fontWeight="600" color="text" flex={1}>
          {task.title}
        </Text>
        <button type="button" className="kb-handle" aria-label={`Drag ${task.title}`} {...bind()}>
          ⠿
        </button>
      </XStack>
      <TaskMeta task={task} directory={directory} now={now} />
      <MoveMenu task={task} move={move} onMoved={(s) => announce(label(s))} />
    </li>
  );
}

export function TaskBoard({
  tasks,
  directory,
  move,
  now = new Date(),
}: BoardProps): React.JSX.Element {
  const columns = groupByStatus(tasks);
  const boardRef = useRef<HTMLDivElement>(null);
  const [drag, setDrag] = useState<DragState | undefined>(undefined);
  const [message, setMessage] = useState("");

  function columnRects(): ColumnRect[] {
    const board = boardRef.current;
    if (!board) return [];
    return [...board.querySelectorAll<HTMLElement>("[data-column]")].flatMap((el) => {
      const status = TASK_STATUSES.find((s) => s === el.dataset["column"]);
      if (!status) return [];
      const r = el.getBoundingClientRect();
      return [{ status, left: r.left, right: r.right, top: r.top, bottom: r.bottom }];
    });
  }

  function onDrag(id: string, active: boolean, dx: number, dy: number, x: number, y: number): void {
    const over = columnAtPoint(columnRects(), x, y);
    if (active) {
      setDrag({ id, dx, dy, over });
      return;
    }
    setDrag(undefined);
    const task = tasks.find((t) => t.id === id);
    if (!task || !over) return;
    const board = boardRef.current;
    const cards = [
      ...(board?.querySelectorAll<HTMLElement>(`[data-column="${over}"] [data-card]`) ?? []),
    ]
      .filter((el) => el.dataset["card"] !== id)
      .map((el) => el.getBoundingClientRect());
    const index = indexAtY(cards, y);
    // Dropped back where it was: nothing to do.
    if (over === task.status && Math.abs(dx) + Math.abs(dy) < 4) return;
    void move(id, over, index);
    setMessage(`Moved ${task.title} to ${STATUS_LABEL[over]}`);
  }

  return (
    <YStack gap="3">
      <div className="kb-visually-hidden" role="status" aria-live="polite">
        {message}
      </div>
      <div className="kb-board" ref={boardRef}>
        {TASK_STATUSES.map((status) => (
          <section
            key={status}
            className="kb-col"
            data-column={status}
            data-over={drag?.over === status ? "true" : undefined}
            aria-label={`${STATUS_LABEL[status]} column`}
          >
            <XStack justifyContent="space-between" alignItems="center">
              <H2>{STATUS_LABEL[status]}</H2>
              <Chip tone="muted">{columns[status].length}</Chip>
            </XStack>
            <ul className="kb-list">
              {columns[status].map((task, index) => (
                <Card
                  key={task.id}
                  task={task}
                  index={index}
                  columnSize={columns[status].length}
                  directory={directory}
                  now={now}
                  move={move}
                  drag={drag}
                  onDrag={onDrag}
                  announce={setMessage}
                />
              ))}
            </ul>
            {columns[status].length === 0 ? (
              <Muted>Nothing here. Drop a task or use its Move menu.</Muted>
            ) : null}
          </section>
        ))}
      </div>
    </YStack>
  );
}
