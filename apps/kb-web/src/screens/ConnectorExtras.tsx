// Per-connector extras on the Accounts tab: pairing WhatsApp, linking Signal and the Home Assistant
// sync items waiting for the owner. QR codes are credentials while valid: they are fetched only on
// request, never cached, and dropped as soon as the panel closes.
import { useEffect, useState } from "react";
import { useApp } from "../lib/app";
import type { HASyncResolve } from "../lib/api";
import type { Connector, HASyncMark, WhatsAppPairing } from "../lib/schemas";
import { useQuery } from "../lib/useQuery";
import { ErrorNote, Muted, Text, XStack, YStack, formatWhen } from "../ui/kit";

/** How often the WhatsApp pairing state is polled while the QR is shown (the QR rotates). */
export const PAIRING_POLL_MS = 2500;
const PAIRING_MAX_BACKOFF_MS = 30_000;
/**
 * How long the panel keeps polling. Every poll is an audited request, so a panel left open must
 * not poll forever.
 */
export const PAIRING_WINDOW_MS = 3 * 60_000;

const QR_STYLE: React.CSSProperties = { width: 240, height: 240, imageRendering: "pixelated" };

function messageOf(e: unknown): string {
  return e instanceof Error ? e.message : "Request failed";
}

function WhatsAppPairingPanel(): React.JSX.Element {
  const { api } = useApp();
  const [open, setOpen] = useState(false);
  const [pairing, setPairing] = useState<WhatsAppPairing | undefined>(undefined);
  const [error, setError] = useState<string | undefined>(undefined);
  const [timedOut, setTimedOut] = useState(false);

  useEffect(() => {
    if (!open) return;
    let live = true;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let failures = 0;
    const deadline = Date.now() + PAIRING_WINDOW_MS;
    const later = (ms: number): void => {
      if (Date.now() + ms > deadline) {
        setOpen(false);
        setPairing(undefined);
        setError(undefined);
        setTimedOut(true);
        return;
      }
      timer = setTimeout(() => void poll(), ms);
    };
    const poll = async (): Promise<void> => {
      try {
        const p = await api.whatsappPairing();
        if (!live) return;
        failures = 0;
        setPairing(p);
        setError(undefined);
        if (p.state !== "connected") later(PAIRING_POLL_MS);
      } catch (e) {
        if (!live) return;
        // The QR rotates: never leave an expired one on screen. Keep trying with backoff (the
        // bridge may be restarting) while the panel is open.
        setPairing(undefined);
        setError(messageOf(e));
        failures += 1;
        const wait = Math.min(PAIRING_POLL_MS * 2 ** failures, PAIRING_MAX_BACKOFF_MS);
        later(wait);
      }
    };
    void poll();
    return () => {
      live = false;
      if (timer !== undefined) clearTimeout(timer);
    };
  }, [api, open]);

  const close = (): void => {
    setOpen(false);
    setPairing(undefined);
    setError(undefined);
  };

  return (
    <YStack gap="2">
      <XStack gap="3" flexWrap="wrap">
        {open ? (
          <button type="button" className="kb-btn" onClick={close}>
            Hide
          </button>
        ) : (
          <button
            type="button"
            className="kb-btn"
            onClick={() => {
              setTimedOut(false);
              setOpen(true);
            }}
          >
            Pair device
          </button>
        )}
      </XStack>
      {open && pairing?.state === "connected" ? (
        <Text color="success">
          Connected as {pairing.number ? `+${pairing.number}` : "the linked number"}.
        </Text>
      ) : null}
      {open && pairing?.state === "qr" ? (
        <YStack gap="2">
          <Muted>
            In WhatsApp on your phone: Settings, Linked devices, Link a device, then scan this code.
          </Muted>
          {pairing.png ? (
            <img src={pairing.png} alt="WhatsApp pairing QR code" style={QR_STYLE} />
          ) : (
            <Muted>The QR image could not be rendered; try again in a few seconds.</Muted>
          )}
        </YStack>
      ) : null}
      {open && pairing !== undefined && pairing.state !== "qr" && pairing.state !== "connected" ? (
        <Muted>Waiting for the bridge to offer a pairing code.</Muted>
      ) : null}
      {timedOut ? <Muted>Pairing timed out. Press Pair device to try again.</Muted> : null}
      {error ? <ErrorNote message={error} /> : null}
    </YStack>
  );
}

function pngDataURL(blob: Blob): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.addEventListener("load", () => resolve(String(reader.result)));
    reader.addEventListener("error", () => reject(new Error("Could not read the pairing code")));
    reader.readAsDataURL(new Blob([blob], { type: "image/png" }));
  });
}

function SignalLinkPanel(): React.JSX.Element {
  const { api } = useApp();
  const [url, setUrl] = useState<string | undefined>(undefined);
  const [error, setError] = useState<string | undefined>(undefined);
  const [busy, setBusy] = useState(false);

  async function load(): Promise<void> {
    setBusy(true);
    setError(undefined);
    try {
      const blob = await api.signalQR();
      // A data: URL, not an object URL: the page CSP allows img-src 'self' data: only.
      setUrl(await pngDataURL(blob));
    } catch (e) {
      setUrl(undefined);
      setError(messageOf(e));
    } finally {
      setBusy(false);
    }
  }

  return (
    <YStack gap="2">
      <XStack gap="3" flexWrap="wrap">
        <button type="button" className="kb-btn" disabled={busy} onClick={() => void load()}>
          {url === undefined ? "Link device" : "New code"}
        </button>
        {url !== undefined ? (
          <button type="button" className="kb-btn" onClick={() => setUrl(undefined)}>
            Hide
          </button>
        ) : null}
      </XStack>
      {url !== undefined ? (
        <YStack gap="2">
          <Muted>
            In Signal on your phone: Settings, Linked devices, Link new device, then scan this code.
          </Muted>
          <img src={url} alt="Signal link QR code" style={QR_STYLE} />
        </YStack>
      ) : null}
      {error ? <ErrorNote message={error} /> : null}
    </YStack>
  );
}

const MARK_LABEL: Record<string, string> = {
  ha_deleted: "Deleted in Home Assistant",
  kb_deleted: "Deleted in kbase",
};

function HASyncMarksPanel(): React.JSX.Element | null {
  const { api } = useApp();
  const marks = useQuery(() => api.haSyncMarked(), [api]);
  const [error, setError] = useState<string | undefined>(undefined);
  const list = marks.data ?? [];

  async function resolve(m: HASyncMark, how: HASyncResolve): Promise<void> {
    setError(undefined);
    try {
      await api.resolveHASync(m.kind, m.kb_id, how);
      marks.reload();
    } catch (e) {
      setError(messageOf(e));
    }
  }

  if (marks.error) return <ErrorNote message={`Couldn't load sync items: ${marks.error}`} />;
  if (list.length === 0 && !error) return null;
  return (
    <YStack gap="2">
      <Text fontWeight="700" color="text">
        Sync items waiting for you
      </Text>
      <Muted>
        A deletion on one side is never copied to the other. Recreate an item on the side it was
        deleted from, keep it only on the other side (it then stops syncing), or mark a task that
        was ticked off and cleared in Home Assistant as done.
      </Muted>
      <ul aria-label="Sync items waiting for you" className="kb-list">
        {list.map((m) => (
          <li key={`${m.kind}/${m.kb_id}`}>
            <XStack gap="3" justifyContent="space-between" alignItems="center" flexWrap="wrap">
              <YStack gap="1">
                <Text color="text">
                  {MARK_LABEL[m.state] ?? m.state}: {m.kind} {m.title ? `"${m.title}"` : m.kb_id} (
                  {m.ha_entity})
                </Text>
                <Muted>
                  {m.note ? `${m.note}. ` : ""}Since {formatWhen(m.last_synced_at)}
                </Muted>
              </YStack>
              <XStack gap="2" flexWrap="wrap">
                {m.kind === "task" && m.state === "ha_deleted" ? (
                  <button
                    type="button"
                    className="kb-btn"
                    onClick={() => void resolve(m, "complete")}
                  >
                    Mark done
                  </button>
                ) : null}
                <button type="button" className="kb-btn" onClick={() => void resolve(m, "unlink")}>
                  {m.state === "ha_deleted" ? "Keep only in kbase" : "Keep only in Home Assistant"}
                </button>
                <button
                  type="button"
                  className="kb-btn"
                  onClick={() => void resolve(m, "recreate")}
                >
                  {m.state === "ha_deleted" ? "Recreate in Home Assistant" : "Recreate in kbase"}
                </button>
              </XStack>
            </XStack>
          </li>
        ))}
      </ul>
      {error ? <ErrorNote message={error} /> : null}
    </YStack>
  );
}

/** The extra panel for a configured connector, or null when it has none. */
export function ConnectorExtras({
  connector: c,
}: {
  connector: Connector;
}): React.JSX.Element | null {
  if (c.status === "not_configured" || c.status === "unavailable") return null;
  switch (c.kind) {
    case "whatsapp":
      return <WhatsAppPairingPanel />;
    case "signal":
      return <SignalLinkPanel />;
    case "homeassistant":
      return <HASyncMarksPanel />;
    default:
      return null;
  }
}
