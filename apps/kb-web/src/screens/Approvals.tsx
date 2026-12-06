// Approvals: parked agent tool calls. Approve and Deny are enabled only when the signed-in principal
// is human; the backend enforces the same rule (403 for machines, and no self-approval), so this
// is a courtesy, not the control.
import { useState } from "react";
import { useApp } from "../lib/app";
import { useDirectory } from "../lib/directory";
import type { Approval } from "../lib/schemas";
import { useQuery } from "../lib/useQuery";
import {
  ApprovalChip,
  Empty,
  ErrorNote,
  H2,
  Loading,
  Muted,
  Page,
  Text,
  XStack,
  YStack,
  formatWhen,
} from "../ui/kit";

export function ApprovalsScreen(): React.JSX.Element {
  const { api, principal } = useApp();
  const directory = useDirectory();
  const approvals = useQuery(() => api.approvals(), [api]);
  const [busy, setBusy] = useState<string | undefined>(undefined);
  const [error, setError] = useState<string | undefined>(undefined);
  // Only a confirmed machine token (or a pending probe) disables decisions; the backend decides.
  const human = principal !== "machine" && principal !== "loading";

  async function decide(a: Approval, decision: "approve" | "deny"): Promise<void> {
    setBusy(a.id);
    setError(undefined);
    try {
      await api.decide(a.id, decision);
      approvals.reload();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Decision failed");
    } finally {
      setBusy(undefined);
    }
  }

  const list = approvals.data ?? [];
  const pending = list.filter((a) => a.status === "pending");
  const decided = list.filter((a) => a.status !== "pending");

  const row = (a: Approval): React.JSX.Element => (
    <li key={a.id} className="kb-card" data-approval={a.id}>
      <YStack gap="3">
        <XStack gap="2" justifyContent="space-between" alignItems="center" flexWrap="wrap">
          <XStack gap="2" alignItems="center">
            <Text fontWeight="700" color="text">
              {a.tool}
            </Text>
            <ApprovalChip status={a.status} />
          </XStack>
          <Muted>requested by {directory.actorName(a.agent_id)}</Muted>
        </XStack>
        {a.args !== undefined ? (
          <pre
            aria-label={`Arguments of ${a.tool}`}
            style={{
              margin: 0,
              padding: 12,
              overflowX: "auto",
              borderRadius: 12,
              background: "var(--bgRaised)",
              color: "var(--text)",
              fontSize: 13,
            }}
          >
            {JSON.stringify(a.args, null, 2)}
          </pre>
        ) : null}
        <Muted>
          Created {formatWhen(a.created_at)} ·{" "}
          {a.status === "pending"
            ? `expires ${formatWhen(a.expires_at)}`
            : a.decided_by
              ? `decided by ${directory.actorName(a.decided_by)}`
              : "closed"}
        </Muted>
        {a.status === "pending" ? (
          <XStack gap="3" flexWrap="wrap">
            <button
              type="button"
              className="kb-btn primary"
              disabled={!human || busy === a.id}
              onClick={() => void decide(a, "approve")}
              aria-label={`Approve ${a.tool}`}
            >
              Approve
            </button>
            <button
              type="button"
              className="kb-btn danger"
              disabled={!human || busy === a.id}
              onClick={() => void decide(a, "deny")}
              aria-label={`Deny ${a.tool}`}
            >
              Deny
            </button>
          </XStack>
        ) : null}
      </YStack>
    </li>
  );

  return (
    <Page title="Approvals" subtitle="Agent actions waiting for a human decision">
      {principal === "machine" ? (
        <div className="kb-card" role="note">
          <Text color="warning">
            You are signed in with a non-human token, so decisions are disabled. Sign in with a
            human agent token to approve or deny.
          </Text>
        </div>
      ) : null}
      {error ? <ErrorNote message={error} /> : null}
      {approvals.error ? <ErrorNote message={approvals.error} onRetry={approvals.reload} /> : null}
      {approvals.loading && list.length === 0 ? <Loading /> : null}
      <section aria-label="Pending approvals">
        <YStack gap="3">
          <H2>Pending</H2>
          {pending.length === 0 && !approvals.loading ? (
            <Empty>Nothing is waiting for you.</Empty>
          ) : null}
          <ul className="kb-list">{pending.map(row)}</ul>
        </YStack>
      </section>
      {decided.length > 0 ? (
        <section aria-label="Decided approvals">
          <YStack gap="3">
            <H2>History</H2>
            <ul className="kb-list">{decided.map(row)}</ul>
          </YStack>
        </section>
      ) : null}
    </Page>
  );
}
