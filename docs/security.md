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
- **Other websites:** requests with a foreign `Origin` or a cross-site
  `Sec-Fetch-Site` are rejected, so a page open in the same browser cannot
  use the API.
- **Input validation:** phone numbers to register must be E.164, codes are
  digits only, chats are addressed by UUID or group id, message text is
  limited to 64 KB and a file to 100 MB. Request bodies with unknown fields
  are refused.
- **No HTML from messages:** the page creates text nodes only, and the
  Content-Security-Policy allows no inline scripts and no other servers.
- **Files:** only common image, audio and video types are shown inline;
  everything else, including SVG and HTML, is a download. Files from disk
  are served only from `data_dir/attachments`.
- **Optional token:** setting `web_token` in settings requires
  `Authorization: Bearer <token>` (or `X-Token`) on all API routes
  except `/api/health`. Useful if another local process should not
  access the API; the page cannot send the token and does not work with it.

## Residual risks

- Anyone with local access to the machine can use the page — that is
  the intended trust model (same as Signal Desktop on the same machine).
- Message history lives in plain JSON at `data/messages.json` (mode
  `0600`), and files sent from here in `data/attachments`. Encrypt that
  directory if you need confidentiality at rest. Deleted and expired
  messages are removed from both, but not from your backups.
- signal-cli itself holds the account key store; protect `~/.local/share/signal-cli`
  with the same care as a Signal key file. Settings (`~/.signal/settings.json`,
  mode `0600`) may contain `web_token` — keep it private too.
- Do not run the server behind a reverse proxy or tunnel: the loopback
  checks assume direct browser-to-server connections.
