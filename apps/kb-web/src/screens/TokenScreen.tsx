// Token entry. The token stays in memory unless "Remember on this device" is ticked, and is checked
// against the backend (GET /overview) before the app opens, so a wrong token fails here.
import { useState } from "react";
import { ApiError } from "../lib/api";
import { useApp } from "../lib/app";
import { authStore, type AuthStore } from "../lib/auth";
import { Text, XStack, YStack } from "../ui/kit";

export function TokenScreen({ store = authStore }: { store?: AuthStore }): React.JSX.Element {
  const { api } = useApp();
  const [token, setToken] = useState("");
  const [persist, setPersist] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | undefined>(undefined);

  async function submit(event: React.FormEvent): Promise<void> {
    event.preventDefault();
    const value = token.trim();
    if (value === "") {
      setError("Enter the agent token.");
      return;
    }
    setBusy(true);
    setError(undefined);
    // Checked before it is stored, so a wrong token never opens the app (and never reaches storage).
    try {
      await api.check(value);
      store.set(value, persist);
    } catch (e) {
      setError(
        e instanceof ApiError && e.status === 401
          ? "The backend rejected that token."
          : e instanceof ApiError && e.status === 403
            ? "That token is valid but lacks the kb.tasks:read capability."
            : e instanceof Error
              ? e.message
              : "Could not connect.",
      );
    } finally {
      setBusy(false);
    }
  }

  return (
    <YStack minHeight="100vh" alignItems="center" justifyContent="center" padding="4">
      <form
        className="kb-card glow"
        style={{ width: "min(100%, 420px)" }}
        onSubmit={(e) => void submit(e)}
      >
        <YStack gap="4">
          <YStack gap="1">
            <Text
              render="h1"
              fontFamily="heading"
              fontSize="8"
              fontWeight="700"
              color="text"
              margin={0}
            >
              Knowledge Base
            </Text>
            <Text color="textMuted" fontSize="3">
              Sign in with the bearer token of your human agent identity.
            </Text>
          </YStack>
          <label className="kb-label">
            Agent token
            <input
              className="kb-input"
              type="password"
              autoComplete="off"
              spellCheck={false}
              value={token}
              onChange={(e) => setToken(e.target.value)}
              aria-describedby="token-help"
            />
          </label>
          <label className="kb-row" style={{ gap: 8 }}>
            <input
              type="checkbox"
              checked={persist}
              onChange={(e) => setPersist(e.target.checked)}
            />
            <span id="token-help">Remember on this device (stored in this browser)</span>
          </label>
          {error ? (
            <Text role="alert" color="danger" fontSize="3">
              {error}
            </Text>
          ) : null}
          <XStack>
            <button type="submit" className="kb-btn primary" disabled={busy}>
              {busy ? "Checking…" : "Connect"}
            </button>
          </XStack>
        </YStack>
      </form>
    </YStack>
  );
}
