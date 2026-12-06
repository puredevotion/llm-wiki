// The list view of the same tasks the board shows: ordered by column, then position, each row with
// the same Move menu.
import type { Task } from "../../lib/schemas";
import { groupByStatus } from "../../lib/tasks";
import { Empty, Text, TaskStatusChip, XStack, YStack } from "../../ui/kit";
import { MoveMenu, TaskMeta, type BoardProps } from "./TaskBoard";
import { TASK_STATUSES } from "../../lib/schemas";

export function TaskList({
  tasks,
  directory,
  move,
  now = new Date(),
}: BoardProps): React.JSX.Element {
  const columns = groupByStatus(tasks);
  const ordered: Task[] = TASK_STATUSES.flatMap((s) => columns[s]);
  if (ordered.length === 0) return <Empty>No tasks match these filters.</Empty>;
  return (
    <ul className="kb-list" aria-label="Tasks">
      {ordered.map((task) => (
        <li key={task.id} className="kb-card" data-task={task.id}>
          <YStack gap="2">
            <XStack gap="3" alignItems="center" justifyContent="space-between" flexWrap="wrap">
              <XStack gap="3" alignItems="center" flex={1}>
                <TaskStatusChip status={task.status} />
                <Text fontWeight="600" color="text">
                  {task.title}
                </Text>
              </XStack>
              <MoveMenu task={task} move={move} />
            </XStack>
            <TaskMeta task={task} directory={directory} now={now} />
          </YStack>
        </li>
      ))}
    </ul>
  );
}
