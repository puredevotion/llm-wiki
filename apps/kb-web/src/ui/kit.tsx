// Small shared presentation pieces. Layout and type come from Tamagui (YStack, XStack, Text with
// theme tokens); glass, chips and controls are the classes in global.css.
import "./config";
import { Text, XStack, YStack } from "tamagui";
import { STATUS_LABEL } from "../lib/tasks";
import type { ApprovalStatus, ProjectStatus, TaskStatus } from "../lib/schemas";

export { Text, XStack, YStack };

export function Page({
  title,
  subtitle,
  actions,
  children,
}: {
  title: string;
  subtitle?: string;
  actions?: React.ReactNode;
  children: React.ReactNode;
}): React.JSX.Element {
  return (
    <YStack gap="5">
      <XStack gap="3" justifyContent="space-between" alignItems="flex-end" flexWrap="wrap">
        <YStack gap="1">
          <Text
            render="h1"
            fontFamily="heading"
            fontSize="8"
            fontWeight="700"
            color="text"
            letterSpacing={-0.4}
            margin={0}
          >
            {title}
          </Text>
          {subtitle ? (
            <Text fontSize="3" color="textMuted">
              {subtitle}
            </Text>
          ) : null}
        </YStack>
        {actions}
      </XStack>
      {children}
    </YStack>
  );
}

export function H2({ children }: { children: React.ReactNode }): React.JSX.Element {
  return (
    <Text render="h2" fontFamily="heading" fontSize="6" fontWeight="600" color="text" margin={0}>
      {children}
    </Text>
  );
}

export function H3({ children }: { children: React.ReactNode }): React.JSX.Element {
  return (
    <Text render="h3" fontFamily="heading" fontSize="5" fontWeight="600" color="text" margin={0}>
      {children}
    </Text>
  );
}

export function Muted({ children }: { children: React.ReactNode }): React.JSX.Element {
  return (
    <Text fontSize="3" color="textMuted">
      {children}
    </Text>
  );
}

export type Tone = "primary" | "secondary" | "warning" | "success" | "danger" | "muted";

export function Chip({
  tone = "muted",
  children,
}: {
  tone?: Tone;
  children: React.ReactNode;
}): React.JSX.Element {
  return <span className={`kb-chip ${tone}`}>{children}</span>;
}

const STATUS_TONE: Record<TaskStatus, Tone> = {
  inbox: "warning",
  next: "primary",
  in_progress: "success",
  waiting: "secondary",
  someday: "muted",
  done: "success",
};
export const TaskStatusChip = ({ status }: { status: TaskStatus }): React.JSX.Element => (
  <Chip tone={STATUS_TONE[status]}>{STATUS_LABEL[status]}</Chip>
);

const PROJECT_TONE: Record<ProjectStatus, Tone> = {
  active: "success",
  paused: "warning",
  done: "muted",
};
export const ProjectStatusChip = ({ status }: { status: ProjectStatus }): React.JSX.Element => (
  <Chip tone={PROJECT_TONE[status]}>{status}</Chip>
);

const APPROVAL_TONE: Record<ApprovalStatus, Tone> = {
  pending: "warning",
  approved: "success",
  denied: "danger",
  expired: "muted",
};
export const ApprovalChip = ({ status }: { status: ApprovalStatus }): React.JSX.Element => (
  <Chip tone={APPROVAL_TONE[status]}>{status}</Chip>
);

export function Loading(): React.JSX.Element {
  return (
    <Text color="textMuted" role="status">
      Loading…
    </Text>
  );
}

export function ErrorNote({
  message,
  onRetry,
}: {
  message: string;
  onRetry?: () => void;
}): React.JSX.Element {
  return (
    <div className="kb-card" role="alert">
      <XStack gap="3" alignItems="center" flexWrap="wrap">
        <Text color="danger" fontWeight="600">
          {message}
        </Text>
        {onRetry ? (
          <button type="button" className="kb-btn small" onClick={onRetry}>
            Retry
          </button>
        ) : null}
      </XStack>
    </div>
  );
}

export function Empty({ children }: { children: React.ReactNode }): React.JSX.Element {
  return (
    <div className="kb-card">
      <Muted>{children}</Muted>
    </div>
  );
}

/** The date as the reader's locale writes it; empty for a missing value. */
export function formatWhen(iso: string | undefined): string {
  if (iso === undefined) return "";
  const d = new Date(iso);
  return Number.isNaN(d.getTime())
    ? iso
    : d.toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });
}

export function formatDay(iso: string | undefined): string {
  if (iso === undefined) return "";
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) ? iso : d.toLocaleDateString(undefined, { dateStyle: "medium" });
}
