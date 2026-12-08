# WhatsApp bridge

`apps/wa-bridge` is a Baileys (`@whiskeysockets/baileys`, pinned) sidecar. It links to WhatsApp as a
companion device of a **secondary number** and exposes a small bearer-token HTTP API. The kbase
backend is its only client (connector kind `whatsapp`, MCP tool `kb.whatsapp`). These manifests are
for the owner to port into the homelab repo; they contain no real secrets.

## Ban-risk note (ADR 0004, decision 3)

Baileys is an unofficial client of WhatsApp Web. WhatsApp can ban a number that uses it, and the
owner has accepted that risk. Therefore: use a secondary number that you can lose, never your main
one; keep volume low (the bridge limits sends to 6 per minute by default, and every send by an
agent is queued for human approval unless explicitly promoted); do not message people who have not
written to you first; do not send bulk or repetitive text.

## Safety properties

- Inbound message text is untrusted data. `kb.whatsapp` marks every message and the batch with
  `untrusted: true` plus a notice. An agent that reads WhatsApp should not hold unattended outbound
  or physical-action powers.
- `whatsapp.read` (status, messages) is for agents; `whatsapp.send` should be granted at the
  `approve` tier. With no grant a call is denied. The owner can delegate both (the human principal
  holds `whatsapp.*`).
- The bridge never logs message bodies, recipients or tokens. Baileys' own logger is silenced.
- Auth state is on the PVC `wa-bridge-data`; treat it as a credential.
- One replica, `Recreate` strategy: two pods on one session would log each other out.

## Deploy

1. Build and push `apps/wa-bridge` (`docker build -t <registry>/wa-bridge:<tag> apps/wa-bridge`) and set
   the image in `deployment.yaml`.
2. Create the Secret `wa-bridge-token` (key `token`, 24+ random characters; create it with `kubectl create secret generic wa-bridge-token --from-literal=token=...` or your secret manager, never in git; surrounding whitespace is trimmed).
3. Adjust the namespace and the kbase pod label in `networkpolicy.yaml`, then
   `kubectl apply -k deploy/k8s/whatsapp-bridge`.
4. In kbase (Profile, connected accounts) save the `whatsapp` connector:
   `bridge_url` = `http://wa-bridge.kbase.svc:8787`, `bridge_token` = the same token.

## Pairing

1. Make sure the bridge pod is running and the connector is saved.
2. In the web UI open Profile, Accounts, WhatsApp and press Pair device (it polls
   `GET /api/v1/connectors/whatsapp/qr` and stops once connected), or as the
   owner: `curl -H "Authorization: Bearer $HUMAN_TOKEN" https://<kbase>/api/v1/connectors/whatsapp/qr`.
3. On the secondary phone: WhatsApp, Settings, Linked devices, Link a device, scan the QR. The code
   rotates every ~20 seconds, so the view must poll.
4. `state` turns `connected` and the connector's Test button reports ok. The session survives
   restarts (volume). To unlink: remove the device on the phone (WhatsApp, Linked devices), or call
   `POST /logout` on the bridge through `kubectl -n kbase port-forward deploy/wa-bridge 8787` with
   the bridge token (the NetworkPolicy lets only the kbase pod reach the bridge, and kbase has no
   logout route); the bridge then clears its session and shows a new QR.

## Bridge API (bearer token on every route; default bind 127.0.0.1)

| Route | Result |
| --- | --- |
| `GET /status` | `{"state":"disconnected"\|"qr"\|"connected","number":"316..."\|null}` |
| `GET /qr` | `{"qr":"<string>","png":"data:image/png;base64,..."}` only while `state` is `qr`, else 404. `Cache-Control: no-store` |
| `POST /send` `{"to","text"}` | `{"ok":true}`; 400 bad input, 409 not connected, 429 rate limited (`Retry-After`), 502 send failed |
| `GET /messages?since=&chat=&limit=` | `{"messages":[{"id","chat","sender","time","received","text","edit_of"?}],"more":bool,"next_since"?}`, oldest first, bounded buffer (default 500, in memory). `since` (RFC 3339 or unix seconds, inclusive) filters on `received`, the bridge's receive time (strictly increasing). With `since` the oldest `limit` messages are returned; `more` is true when more match and `next_since` is the `since` for the next page. Without `since` the newest `limit` are kept and `more` says older ones were left out. `edit_of` is set only when the edited message is still buffered and came from the same sender in the same chat |
| `POST /logout` | unlinks the device, wipes the session and buffer, starts pairing again |

Config (env): `WA_BRIDGE_TOKEN` (required, 24+ chars), `WA_BRIDGE_HOST` (default `127.0.0.1`; the
image sets `0.0.0.0`), `WA_BRIDGE_PORT` (8787), `WA_AUTH_DIR` (`/data/auth`), `WA_SEND_PER_MINUTE` (6),
`WA_BUFFER_SIZE` (500).

## Web UI contract (for the UI agent)

`GET /api/v1/connectors/whatsapp/qr`, human token only (machine tokens get 403), never cached
(`Cache-Control: no-store`). Poll every 2 to 3 seconds while the pairing view is open and stop when
`state` is `connected`.

```json
{ "state": "qr", "qr": "2@...", "png": "data:image/png;base64,..." }
{ "state": "connected", "number": "31612345678" }
{ "state": "disconnected" }
```

- `state` is `disconnected`, `qr` or `connected`. `qr` and `png` are present only while `state` is `qr`;
  `png` may be absent, in which case render `qr` with a client-side QR library.
- Errors: 409 connector not configured (show the form), 502 bridge unreachable or token rejected
  (body is a generic message), 401/403 not a human session.
- Do not store the QR in localStorage, logs or the page cache; show it as an `<img src>` data URL.
- The connector form fields are `bridge_url` and `bridge_token` (secret) via the existing
  `PUT /api/v1/connectors/whatsapp`; `POST /api/v1/connectors/whatsapp/test` checks `/status` and
  fails with "not paired" until the QR was scanned.
