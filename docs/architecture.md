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

1. **Daemon:** `main` starts `signal-cli -a <account> daemon --http
   127.0.0.1:7584 --no-receive-stdout` and waits for `/api/v1/check`.
   The daemon receives messages on start by default.
2. **Send:** UI `POST /api/send` `{chat_id, text}` → the server
   chooses a timestamp (now − 5 ms, never reused), stores the
   message as `sending`, then calls JSON-RPC `send` addressed by
   chat id (`recipient`, `groupId`, or `noteToSelf`), and marks it
   `sent` or `failed` (kept either way).
3. **Receive:** a consumer goroutine reads `GET /api/v1/events` (SSE),
   decodes typed envelopes, and passes each through the single
   `Store.ApplyEnvelope` function (direct/group/sync-sent messages,
   edits, reactions, deletes, receipts, sync reads). It broadcasts
   a refresh hint to UI SSE subscribers. Reconnects use
   `Last-Event-ID` so the daemon replays missed events; replays
   are harmless. Chats are UUIDs or `group:<base64 id>` (own UUID =
   Note to Self); messages are `author:timestamp`.
4. **Link / register / verify:** CLI subprocesses only
   (`link` — no `-a`; `-a <number> register`, `-a <account> verify
   <code>`), because single-account daemons do not offer these via
   JSON-RPC. `link` is for existing accounts (scan the printed
   `sgnl://linkdevice` URI with the phone); register/verify are for
   new numbers only.
5. **Read:** `GET /api/conversations` (enriched with contact/group
   names and chat type) and `GET /api/messages?chat_id=…` are
   served from the local store. Contacts and groups are loaded
   from `listContacts`/`listGroups` when the daemon comes up and
   reloaded on sync events.
6. **Messaging features:** opening a chat marks it read (`POST
   /api/read`, one `sendReceipt` per author); delivery status only
   moves forward; typing indicators flow through UI SSE without
   being stored; attachments are uploaded to `data_dir/attachments`
   and sent as data URIs, and received ones are fetched with
   `getAttachment` (inline only for safe raster image/audio/video
   types); replies, reactions, edits and deletes go through
   `send`/`sendReaction`/`remoteDelete`; disappearing messages
   are purged from send/read time; formatting (styles/mentions)
   is applied in the browser as DOM nodes.
7. **Managing chats:** avatars via `getAvatar` (cached, initials
   fallback); details panel from the contacts/groups cache; local
   pin/mute/archive flags; block/unblock; group create/rename/
   add/leave via `updateGroup`/`quitGroup`; text search; a settings
   screen (devices read-only, theme, notifications); keyboard
   shortcuts (Escape, Ctrl/Cmd+K, arrow keys).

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
  only a refresh hint naming the changed chat; bodies are fetched
  over the API, and the UI refreshes only that chat (full refresh
  on reconnect).
- **Frontend is ES modules** (`static/js/`): api, state, chatlist,
  messages, composer, setup, newchat, details, chatflags, search,
  settings, app — no build step. The UI is a full-height two-pane
  layout (320 px chat list, message view with composer), with
  CSS-variable light/dark themes.
