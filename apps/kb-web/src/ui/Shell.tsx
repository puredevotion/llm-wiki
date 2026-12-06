// The app shell: one <nav> that CSS lays out as bottom tabs on a phone and a left sidebar from 860px,
// plus the install and update affordances and the theme switch.
import { useApp } from "../lib/app";
import { useQuery } from "../lib/useQuery";
import { showInstallDialog, useInstalled, useUpdateReady, applyUpdate } from "../lib/pwa";
import { hrefFor, sectionOf, useRoute } from "../lib/router";
import { setThemePref, useThemePref, type ThemePref } from "../lib/themePref";
import { Text, XStack } from "./kit";

const ICONS: Record<string, string> = {
  overview: "M4 13h6V4H4v9Zm0 7h6v-5H4v5Zm10 0h6V11h-6v9Zm0-16v5h6V4h-6Z",
  tasks: "M9 16.2 4.8 12l-1.4 1.4L9 19 21 7l-1.4-1.4L9 16.2Z",
  projects: "M3 6a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V6Z",
  people:
    "M16 11a3 3 0 1 0-3-3 3 3 0 0 0 3 3Zm-8 0a3 3 0 1 0-3-3 3 3 0 0 0 3 3Zm0 2c-2.3 0-7 1.2-7 3.5V19h14v-2.5C15 14.2 10.3 13 8 13Zm8 0c-.3 0-.6 0-1 .1 1.2.8 2 1.9 2 3.4V19h6v-2.5c0-2.3-4.7-3.5-7-3.5Z",
  companies:
    "M3 21V5l8-3v5l10 3v11H3Zm2-2h4V5L5 6.5V19Zm6 0h8v-7.5l-8-2.4V19Zm-4-2H6v-2h1v2Zm0-4H6v-2h1v2Zm0-4H6V7h1v2Zm7 8h-1v-2h1v2Zm0-4h-1v-2h1v2Zm3 4h-1v-2h1v2Zm0-4h-1v-2h1v2Z",
  approvals:
    "M12 2 4 5v6c0 5 3.4 9.7 8 11 4.6-1.3 8-6 8-11V5l-8-3Zm-1 14-4-4 1.4-1.4L11 13.2l5.6-5.6L18 9l-7 7Z",
  activity: "M13 3a9 9 0 1 0 9 9h-2a7 7 0 1 1-7-7V3Zm-1 5v5l4 2 .8-1.4-3.3-1.6V8H12Z",
};

const TABS = [
  { key: "overview", label: "Overview", path: "/" },
  { key: "tasks", label: "Tasks", path: "/tasks" },
  { key: "projects", label: "Projects", path: "/projects" },
  { key: "people", label: "People", path: "/people" },
  { key: "companies", label: "Companies", path: "/companies" },
  { key: "approvals", label: "Approvals", path: "/approvals" },
  { key: "activity", label: "Activity", path: "/activity" },
] as const;

function Icon({ name }: { name: string }): React.JSX.Element {
  return (
    <svg width="22" height="22" viewBox="0 0 24 24" aria-hidden="true" fill="currentColor">
      <path d={ICONS[name] ?? ""} />
    </svg>
  );
}

function ThemeSwitch(): React.JSX.Element {
  const pref = useThemePref();
  return (
    <label className="kb-label">
      Theme
      <select
        className="kb-select small"
        value={pref}
        onChange={(e) => setThemePref(e.target.value as ThemePref)}
      >
        <option value="dark">Dark</option>
        <option value="light">Light</option>
        <option value="system">System</option>
      </select>
    </label>
  );
}

function PendingBadge(): React.JSX.Element | null {
  const { api } = useApp();
  const pending = useQuery(() => api.approvals("pending"), [api]);
  const n = pending.data?.length ?? 0;
  return n > 0 ? (
    <span className="kb-badge-dot" aria-label={`${String(n)} pending`}>
      {n}
    </span>
  ) : null;
}

export function Shell({ children }: { children: React.ReactNode }): React.JSX.Element {
  const route = useRoute();
  const { signOut, mock } = useApp();
  const installed = useInstalled();
  const updateReady = useUpdateReady();
  const section = sectionOf(route.path);
  return (
    <div className="kb-shell">
      <nav className="kb-nav" aria-label="Main">
        <span className="kb-brand">Knowledge Base</span>
        {TABS.map((tab) => (
          <a
            key={tab.key}
            href={hrefFor(tab.path)}
            aria-current={
              section === tab.key || (tab.key === "overview" && section === "overview")
                ? "page"
                : undefined
            }
          >
            <Icon name={tab.key} />
            <span>{tab.label}</span>
            {tab.key === "approvals" ? <PendingBadge /> : null}
          </a>
        ))}
        <div className="kb-nav-foot">
          <ThemeSwitch />
          {installed ? null : (
            <button type="button" className="kb-btn small" onClick={() => void showInstallDialog()}>
              Install app
            </button>
          )}
          <button type="button" className="kb-btn small" onClick={signOut}>
            Sign out
          </button>
          {mock ? (
            <Text fontSize="2" color="textMuted">
              Mock data (VITE_API_MOCK)
            </Text>
          ) : null}
        </div>
      </nav>
      <main className="kb-main">
        {updateReady ? (
          <div className="kb-card glow" role="status" style={{ marginBottom: 16 }}>
            <XStack gap="3" alignItems="center" flexWrap="wrap">
              <Text color="text">A new version is ready.</Text>
              <button
                type="button"
                className="kb-btn small primary"
                onClick={() => void applyUpdate()}
              >
                Reload
              </button>
            </XStack>
          </div>
        ) : null}
        {children}
      </main>
    </div>
  );
}
