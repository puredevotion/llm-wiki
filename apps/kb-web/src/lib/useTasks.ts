// The task list with optimistic moves: the board updates at once from planMove/applyMove, the POST
// /move follows, and a failure rolls the list back and reports the error.
import { useCallback, useEffect, useRef, useState } from "react";
import { useApi } from "./app";
import type { NewTask, TaskPatch } from "./api";
import type { Task, TaskStatus } from "./schemas";
import { applyMove, planMove } from "./tasks";

export interface TasksStore {
  tasks: Task[];
  loading: boolean;
  error: string | undefined;
  move: (id: string, status: TaskStatus, index: number) => Promise<void>;
  update: (id: string, patch: TaskPatch) => Promise<void>;
  create: (input: NewTask) => Promise<void>;
  reload: () => void;
}

export function useTasks(): TasksStore {
  const api = useApi();
  const [tasks, setTasks] = useState<Task[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | undefined>(undefined);
  const ref = useRef<Task[]>([]);
  ref.current = tasks;

  const reload = useCallback(() => {
    setLoading(true);
    api.tasks().then(
      (list) => {
        setTasks(list);
        setError(undefined);
        setLoading(false);
      },
      (e: unknown) => {
        setError(e instanceof Error ? e.message : "Could not load tasks");
        setLoading(false);
      },
    );
  }, [api]);
  useEffect(reload, [reload]);

  const replace = useCallback((task: Task) => {
    setTasks((list) => list.map((t) => (t.id === task.id ? task : t)));
  }, []);

  const move = useCallback(
    async (id: string, status: TaskStatus, index: number) => {
      const before = ref.current;
      let plan;
      try {
        plan = planMove(before, id, status, index);
      } catch (e) {
        setError(e instanceof Error ? e.message : "Could not move task");
        return;
      }
      const current = before.find((t) => t.id === id);
      if (current && current.status === plan.status && current.position === plan.position) return;
      setTasks(applyMove(before, id, plan));
      try {
        replace(await api.moveTask(id, plan.status, plan.position));
        setError(undefined);
      } catch (e) {
        setTasks(before);
        setError(e instanceof Error ? `Move failed: ${e.message}` : "Move failed");
      }
    },
    [api, replace],
  );

  const update = useCallback(
    async (id: string, patch: TaskPatch) => {
      try {
        replace(await api.updateTask(id, patch));
        setError(undefined);
      } catch (e) {
        setError(e instanceof Error ? `Update failed: ${e.message}` : "Update failed");
      }
    },
    [api, replace],
  );

  const create = useCallback(
    async (input: NewTask) => {
      try {
        const task = await api.createTask(input);
        setTasks((list) => [...list, task]);
        setError(undefined);
      } catch (e) {
        setError(e instanceof Error ? `Create failed: ${e.message}` : "Create failed");
      }
    },
    [api],
  );

  return { tasks, loading, error, move, update, create, reload };
}
