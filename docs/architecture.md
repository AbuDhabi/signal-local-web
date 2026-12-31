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
2. **Send:** UI `POST /api/send` → JSON-RPC `send`
   (`POST /api/v1/rpc`, `params:{recipient, message}`).
   On success the message is also recorded locally so the UI updates
   immediately.
3. **Receive:** a consumer goroutine reads `GET /api/v1/events` (SSE),
   decodes `envelope.dataMessage.message` events, stores them, and
   broadcasts a refresh hint to UI SSE subscribers. Reconnects use
   `Last-Event-ID` so the daemon replays missed events. No polling.
4. **Link / register / verify:** CLI subprocesses only
   (`link` — no `-a`; `-a <number> register`, `-a <account> verify
   <code>`), because single-account daemons do not offer these via
   JSON-RPC. `link` is for existing accounts (scan the printed
   `sgnl://linkdevice` URI with the phone); register/verify are for
   new numbers only.
5. **Read:** `GET /api/conversations` and `GET /api/messages?recipient=…`
   are served purely from the local store.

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
  only a refresh hint; bodies are fetched over the API.
