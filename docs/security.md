# Security model

This is a **localhost-only** tool by design. It is not a multi-user
server and must not be exposed to a network.

## Guarantees

- **Bind restriction:** `web_addr` in `~/.signal/settings.json` must be
  `127.0.0.1`, `::1`, or `localhost`; startup fails otherwise.
- **Request restriction:** middleware rejects requests from non-loopback
  `RemoteAddr` values and non-loopback `Host` headers (DNS rebinding).
- **No external assets:** the UI is embedded and served locally; no
  CDN, analytics, or third-party requests.
- **Input validation:** recipients must be E.164, PINs are digit-only,
  message text is limited to 4096 characters; the UI renders text via
  `textContent` (no HTML injection from message bodies).
- **Optional token:** setting `web_token` in settings requires
  `Authorization: Bearer <token>` (or `X-Token`) on all API routes
  except `/api/health`. Useful if another local process should not
  access the API; the browser UI does not send the token automatically.

## Residual risks

- Anyone with local access to the machine can use the page — that is
  the intended trust model (same as Signal Desktop on the same machine).
- Message history lives in plain JSON at `data/messages.json` (mode
  `0600`). Encrypt or back up that directory if you need confidentiality
  at rest.
- signal-cli itself holds the account key store; protect `~/.local/share/signal-cli`
  with the same care as a Signal key file. Settings (`~/.signal/settings.json`,
  mode `0600`) may contain `web_token` — keep it private too.
- Do not run the server behind a reverse proxy or tunnel: the loopback
  checks assume direct browser-to-server connections.
