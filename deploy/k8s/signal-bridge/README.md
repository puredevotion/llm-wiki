# Signal bridge

Sidecar for the kbase backend: [bbernhard/signal-cli-rest-api](https://github.com/bbernhard/signal-cli-rest-api),
linked as a **secondary device** of the owner's Signal account (or a dedicated number). The backend
never speaks the Signal protocol; it calls this REST wrapper (`internal/clients/signal`).

These manifests are for porting into the homelab repo (ArgoCD). They contain no secrets.

## Risk

This is an **unofficial** client. Signal can rate-limit or block accounts that use it, and linked-device
keys live on the PVC. Prefer a dedicated number, keep volume low (the backend caps sends at 10 per
hour and every send needs human approval), and expect to re-link occasionally.

## Image and mode

- Image `bbernhard/signal-cli-rest-api:0.102` (latest tag on Docker Hub, checked 2026-12-07).
- `MODE=normal`. In `json-rpc` mode `GET /v1/receive/{number}` is a WebSocket and the backend client
  would not work. Verified from the project README/swagger: `GET /v1/about`,
  `GET /v1/qrcodelink?device_name=` (PNG), `POST /v2/send` (`{message, number, recipients[]}`, 201),
  `GET /v1/receive/{number}?timeout=&max_messages=` (HTTP in normal mode). The paths are constants
  in `internal/clients/signal/client.go`. The exact content type of the QR response is not documented, so
  the client checks the PNG magic bytes instead.
- Data volume: `/home/.local/share/signal-cli` (PVC `signal-bridge-data`).
- Capabilities: all dropped except `CHOWN`, `SETUID` and `SETGID`. The image entrypoint starts as
  root, chowns the data directory to the `signal-api` user and drops to it with `setpriv`; it
  cannot start without these three. The API process itself runs unprivileged.

## Deploy

1. `kubectl apply -k deploy/k8s/signal-bridge` (the kustomization pins `namespace: kbase`; the
   manifests carry no namespace, so a plain `apply -f` lands in the current one, where the
   NetworkPolicy selector matches nothing).
   Check that the NetworkPolicy ingress selector (`app.kubernetes.io/name: kbase`) matches the backend pod.
2. Check: `kubectl exec deploy/kbase -- wget -qO- http://signal-bridge:8080/v1/about`.

## Link the account (QR)

1. Profile page, Accounts tab, Signal: enter Bridge URL `http://signal-bridge:8080`, your number in
   E.164 (`+31612345678`), leave the token empty, Save.
2. On the Signal card press Link device (it loads `GET /api/v1/connectors/signal/qr`) and in Signal on your phone choose
   Settings, Linked devices, Link new device, and scan it. The code changes on every request and is
   short-lived; press New code if it expires.
3. Press Test: it calls `/v1/about` and `/v1/accounts`, and shows "connection ok" only when the
   bridge answers and the configured number is linked there.
4. Give agents access with grants: `signal.read` at `allow`, `signal.send` at `approve`. `kb.*` and
   wildcard read grants do not cover them on purpose (inbound messages are untrusted).

## API contract (for the web QR display)

`GET /api/v1/connectors/signal/qr`

- Auth: human principal with `admin.connectors:manage` (Bearer). Machine agents get 403.
- 200: `image/png` body, headers `Cache-Control: no-store`, `Pragma: no-cache`. Use it as an
  `<img>` source via a fetch with the Authorization header, shown as a `data:` URL (the CSP allows
  `img-src data:`, not `blob:`); never cache or persist it.
- 400: stored settings invalid (check the Bridge URL and number).
- 409: Signal connector not configured (save the Bridge URL and number first), or its stored
  secrets cannot be decrypted with the current `KBASE_SECRET_KEY` (remove the account and add it
  again).
- 503: a stored secret cannot be read because `KBASE_SECRET_KEY` is not set.
- 502: bridge unreachable, or the account is already linked (the bridge returns no QR then).
- 401/403: not logged in / not a human.

## Agent tool

`kb.signal` actions `status`, `messages`, `send`. `messages` consumes messages at the bridge and marks
the output `untrusted`. `send` takes `recipients[]` (E.164, `group.<base64>` or a sender UUID; a received message's `group` is the reply address of that group) and `text` (max 2000).
