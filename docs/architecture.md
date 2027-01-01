# Architecture

## Components

| Component | Responsibility |
|---|---|
| `cmd/server/main.go` | Load config, wire dependencies, start daemon, graceful shutdown. |
| `internal/config` | Load `~/.signal/settings.json` (creating it with defaults if missing); refuse non-loopback web and daemon addresses. |
| `internal/signal` | `Client` interface: daemon JSON-RPC/SSE (`rpc.go`), daemon lifecycle and `link` (`client.go`), CLI register/verify (`cli.go`). |
| `internal/store` | Thread-safe in-memory message store, persisted to JSON. |
| `internal/web` | HTTP handlers, middleware, SSE, embedded static UI. |

## Data flow

1. **Daemon:** the server starts `signal-cli -a <account> daemon --http
   127.0.0.1:7584 --no-receive-stdout --ignore-stories`, waits for
   `/api/v1/check`, and starts it again when it ends. Without an account
   there is nothing to start. Only one such loop runs, and it pauses
   while a device is being linked.
2. **Send:** `POST /api/send` chooses a timestamp (in the past, always
   higher than the last one), stores the message as `sending`, calls
   `send`, and marks it `sent` or `failed`. The call belongs to the
   server, not to the browser's request, so closing the tab does not
   interrupt it. Retry sends the same message with the same timestamp, so
   that other Signal apps can recognise a repeat.
3. **Receive:** one goroutine reads `GET /api/v1/events` (SSE) and passes
   each envelope to `Store.ApplyEvent`, the only place that turns
   envelopes into messages, edits, reactions, deletions, receipts and
   read marks. The last event id is saved together with the result, so
   after a restart the daemon replays what was missed and nothing else.
   A replayed event changes nothing.
4. **Identity:** chats are UUIDs or `group:<base64 id>` (the own UUID is
   Note to Self); messages are `author:timestamp`. The own UUID comes from
   `getUserStatus` or from any sync message and is saved per account.
   Messages stored under the phone number before that move over to it.
5. **Names:** contacts and groups are loaded when the daemon comes up, and
   again after sync events, group changes, timer changes and messages from
   someone unknown. A failed load keeps the old lists. The page is told
   only when something really changed. Pictures are loaded in the
   background when first asked for, a few at a time: signal-cli may have to
   fetch them, and a browser opens only six connections, so nothing that
   the page waits for may depend on Signal's servers without need.
6. **Link / register / verify:** CLI subprocesses, because a daemon for one
   account does not offer these. On success the account is saved to the
   settings and the daemon starts.
7. **Page:** it loads data over the API and listens to `/api/events`, which
   says what changed but never contains message text. Every new connection
   reloads everything on screen.

## Rules for stored messages

- A single message or chat is changed only through `Store.Modify` and
  `Store.ModifyChat`, which run a function under the lock. Nothing is read,
  held during a call to signal-cli and then written back.
- Status moves from `sending` to `failed` or `sent`, then only forward to
  `delivered` and `read`. A receipt for a `failed` message makes it
  delivered. A message still `sending` when the app starts is `failed`.
- The countdown of a disappearing message starts once: when an own message
  is sent, or when a received one is read, here or on the phone.
- A deleted or expired message loses its content and our copies of its
  files. Uploads that no message uses are removed at start after a day.
- If `messages.json` cannot be read, the app stops instead of starting
  empty and overwriting it.

## Design decisions

- **Daemon JSON-RPC, not subprocess polling.** This matches the current
  signal-cli (AsamK v0.14.x) interface: `--json`/`--store` do not
  exist; the daemon's HTTP API is the supported embedding interface
  (see man/signal-cli-jsonrpc.5.adoc). The `Client` interface keeps
  handlers and the store independent of transport.
- **Stdlib only.** No external dependencies, so the project builds
  offline and has no supply-chain surface.
- **Loopback enforcement in two places.** Config rejects non-loopback
  bind/daemon addresses at startup, and middleware rejects requests
  whose `RemoteAddr` or `Host` header is non-loopback (DNS-rebinding
  defence). The daemon itself is also bound to loopback only.
- **No message content over our SSE.** The UI-facing event stream is
  only a hint naming what changed; bodies are fetched over the API.
- **Frontend is ES modules** (`static/js/`), no build step:

  | Module | Responsibility |
  |---|---|
  | `app` | Starts everything; opening chats, events, notifications, keys. |
  | `state`, `api`, `dom`, `text` | Shared state; requests; building and updating elements, menus, dialogs; links, formatting and times (tested with node). |
  | `chatlist` | Chat list and search. |
  | `messages` | The open chat's messages. |
  | `composer` | Writing, replying, editing, files; kept per chat. |
  | `details` | Chat header, its menu and the details panel. |
  | `newchat`, `settings`, `setup` | New chats and groups; settings; linking and the connection banner. |
  | `theme` | Sets light or dark before the page is drawn. |

  Lists are updated by key (`reconcile` in `dom.js`), so that a change
  does not move the scroll position or the keyboard focus.
