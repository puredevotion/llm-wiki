// Profile: the owner's accounts (connector credentials), plus approvals and the audit log. Tabs are
// links (#/profile?tab=...), so every tab is deep-linkable. Secrets are write-only: they are never
// prefilled, never shown, and an empty secret on save means "keep the stored value".
import { useState } from "react";
import { useApp } from "../lib/app";
import { hrefFor, useRoute } from "../lib/router";
import type {
  Connector,
  ConnectorField,
  ConnectorStatus,
  ConnectorTestResult,
} from "../lib/schemas";
import { useQuery } from "../lib/useQuery";
import {
  Chip,
  Empty,
  ErrorNote,
  Loading,
  Muted,
  Page,
  Text,
  XStack,
  YStack,
  formatWhen,
  type Tone,
} from "../ui/kit";
import { ActivityPanel } from "./Activity";
import { ApprovalsPanel } from "./Approvals";
import { ConnectorExtras } from "./ConnectorExtras";

export const PROFILE_TABS = [
  { key: "accounts", label: "Accounts" },
  { key: "approvals", label: "Approvals" },
  { key: "activity", label: "Audit log" },
] as const;
type TabKey = (typeof PROFILE_TABS)[number]["key"];

const STATUS_TONE: Record<ConnectorStatus, Tone> = {
  not_configured: "muted",
  configured: "secondary",
  ok: "success",
  error: "danger",
  unavailable: "warning",
};

function messageOf(e: unknown, fallback: string): string {
  return e instanceof Error ? e.message : fallback;
}

function FieldInput({
  field,
  id,
  value,
  stored,
  onChange,
}: {
  field: ConnectorField;
  id: string;
  value: string;
  stored: boolean;
  onChange: (v: string) => void;
}): React.JSX.Element {
  const common = {
    id,
    value,
    "aria-required": field.required,
    "aria-describedby": field.help ? `${id}-help` : undefined,
    autoComplete: "off",
    placeholder: field.secret && stored ? "set" : undefined,
  };
  return (
    <div className="kb-label">
      <label htmlFor={id}>
        {field.label}
        {field.required ? " *" : ""}
      </label>
      {field.type === "textarea" ? (
        <textarea
          {...common}
          className="kb-input"
          rows={4}
          style={{ padding: 12 }}
          onChange={(e) => onChange(e.target.value)}
        />
      ) : (
        <input
          {...common}
          className="kb-input"
          type={field.type === "password" ? "password" : "text"}
          onChange={(e) => onChange(e.target.value)}
        />
      )}
      {field.help ? <span id={`${id}-help`}>{field.help}</span> : null}
    </div>
  );
}

export function ConnectorCard({
  connector: c,
  onChanged,
}: {
  connector: Connector;
  onChanged: () => void;
}): React.JSX.Element {
  const { api } = useApp();
  const [values, setValues] = useState<Record<string, string>>(() =>
    Object.fromEntries(c.fields.map((f) => [f.key, f.secret ? "" : (c.config[f.key] ?? "")])),
  );
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | undefined>(undefined);
  const [saved, setSaved] = useState(false);
  const [test, setTest] = useState<ConnectorTestResult | undefined>(undefined);
  const readOnly = !c.updatable || c.status === "unavailable";

  async function run(action: () => Promise<void>): Promise<void> {
    setBusy(true);
    setError(undefined);
    setSaved(false);
    setTest(undefined);
    try {
      await action();
    } catch (e) {
      setError(messageOf(e, "Request failed"));
    } finally {
      setBusy(false);
    }
  }

  function save(event: React.SyntheticEvent): void {
    event.preventDefault();
    const missing = c.fields.find(
      (f) =>
        f.required &&
        (values[f.key] ?? "").trim() === "" &&
        !(f.secret && c.configured_secrets.includes(f.key)),
    );
    if (missing) {
      setSaved(false);
      setError(`${missing.label} is required`);
      return;
    }
    const config: Record<string, string> = {};
    for (const f of c.fields) {
      const v = values[f.key] ?? "";
      if (!f.secret || v !== "") config[f.key] = v;
    }
    void run(async () => {
      await api.saveConnector(c.kind, config);
      setValues((prev) =>
        Object.fromEntries(Object.entries(prev).map(([k, v]) => [k, secretKeys.has(k) ? "" : v])),
      );
      setSaved(true);
      onChanged();
    });
  }

  const secretKeys = new Set(c.fields.filter((f) => f.secret).map((f) => f.key));

  return (
    <section className="kb-card" aria-label={c.label}>
      <YStack gap="3">
        <XStack gap="2" justifyContent="space-between" alignItems="center" flexWrap="wrap">
          <Text fontWeight="700" color="text" fontSize="5">
            {c.label}
          </Text>
          <Chip tone={STATUS_TONE[c.status]}>{c.status.replace("_", " ")}</Chip>
        </XStack>
        {c.description ? <Muted>{c.description}</Muted> : null}
        {c.last_checked_at ? <Muted>Last checked {formatWhen(c.last_checked_at)}</Muted> : null}
        {c.last_error ? <Text color="danger">Last error: {c.last_error}</Text> : null}
        {readOnly ? (
          <div role="note">
            <Muted>This account is read-only here and cannot be changed from the app.</Muted>
          </div>
        ) : (
          <form onSubmit={save}>
            <YStack gap="3">
              {c.fields.map((f) => (
                <FieldInput
                  key={f.key}
                  field={f}
                  id={`${c.kind}-${f.key}`}
                  value={values[f.key] ?? ""}
                  stored={c.configured_secrets.includes(f.key)}
                  onChange={(v) => setValues((prev) => ({ ...prev, [f.key]: v }))}
                />
              ))}
              <XStack gap="3" flexWrap="wrap">
                <button type="submit" className="kb-btn primary" disabled={busy}>
                  Save
                </button>
                <button
                  type="button"
                  className="kb-btn"
                  disabled={busy}
                  onClick={() =>
                    void run(async () => {
                      setTest(await api.testConnector(c.kind));
                      onChanged(); // the server stored the result: refresh the chip and last error
                    })
                  }
                >
                  Test
                </button>
                <button
                  type="button"
                  className="kb-btn danger"
                  disabled={busy}
                  onClick={() => {
                    if (!window.confirm(`Remove the ${c.label} account and its stored secrets?`))
                      return;
                    void run(async () => {
                      await api.removeConnector(c.kind);
                      // Clear the form too: kept values would re-create the account on Save.
                      setValues(Object.fromEntries(c.fields.map((f) => [f.key, ""])));
                      onChanged();
                    });
                  }}
                >
                  Remove
                </button>
              </XStack>
            </YStack>
          </form>
        )}
        <ConnectorExtras connector={c} />
        <div aria-live="polite">
          {saved ? <Text color="success">Saved.</Text> : null}
          {test ? (
            <Text color={test.ok ? "success" : "danger"}>
              {test.message || (test.ok ? "OK" : "Failed")}
            </Text>
          ) : null}
        </div>
        {error ? <ErrorNote message={error} /> : null}
      </YStack>
    </section>
  );
}

function AccountsPanel(): React.JSX.Element {
  const { api } = useApp();
  const connectors = useQuery(() => api.connectors(), [api]);
  const list = connectors.data ?? [];
  return (
    <YStack gap="4">
      {connectors.error ? (
        <ErrorNote
          message={`Couldn't load accounts: ${connectors.error}`}
          onRetry={connectors.reload}
        />
      ) : null}
      {connectors.loading && list.length === 0 ? <Loading /> : null}
      {!connectors.loading && !connectors.error && list.length === 0 ? (
        <Empty>No accounts to configure.</Empty>
      ) : null}
      {list.map((c) => (
        <ConnectorCard key={c.kind} connector={c} onChanged={connectors.reload} />
      ))}
    </YStack>
  );
}

export function ProfileScreen(): React.JSX.Element {
  const { query } = useRoute();
  const requested = query.get("tab");
  const tab: TabKey = PROFILE_TABS.find((t) => t.key === requested)?.key ?? "accounts";
  return (
    <Page title="Profile" subtitle="Accounts, approvals and audit log">
      <div role="tablist" aria-label="Profile sections" className="kb-tabs">
        {PROFILE_TABS.map((t) => (
          <a
            key={t.key}
            role="tab"
            href={hrefFor("/profile", { tab: t.key })}
            aria-selected={t.key === tab}
            className={t.key === tab ? "kb-tab active" : "kb-tab"}
          >
            {t.label}
          </a>
        ))}
      </div>
      {tab === "accounts" ? (
        <AccountsPanel />
      ) : tab === "approvals" ? (
        <ApprovalsPanel />
      ) : (
        <ActivityPanel />
      )}
    </Page>
  );
}
