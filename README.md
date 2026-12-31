# signal-local-web

A localhost-only web UI for Signal, backed by the `signal-cli` command-line
client. It replaces the Signal Desktop / mobile app for local use: open the
page in your browser and send / receive messages through your own Signal
account, without exposing anything on the network.

## How it works

```
Browser (127.0.0.1:8080)
    │ HTTP / SSE
    ▼
signal-local-web (Go, stdlib only)
    │ starts: signal-cli -a <account> daemon --http 127.0.0.1:7584
    │ JSON-RPC: POST /api/v1/rpc · SSE: GET /api/v1/events
    ▼
signal-cli daemon ── Signal network
```

The Go server:

- Binds **only** `127.0.0.1` (config refuses `0.0.0.0` and any other
  non-loopback address) and rejects non-loopback requests / Host headers.
- Consumes the daemon's `/api/v1/events` SSE feed and stores messages
  in `data/messages.json` (deduplicated by ID); sends via JSON-RPC.
  `register`/`verify` use the signal-cli CLI subprocess.
- Serves an embedded single-page UI (no build step, no CDN, no external
  assets) plus a small JSON API.
- Uses only the Go standard library — no third-party dependencies.

## Prerequisites

1. `signal-cli` installed via Flatpak (`org.asamk.SignalCli` 0.14.11).
   The server defaults to `flatpak run org.asamk.SignalCli signal-cli`;
   override with `SIGNAL_CLI_CMD` (or `SIGNAL_CLI_BIN` for a plain
   binary). See [docs/signal-cli.md](docs/signal-cli.md).
2. Go 1.18+ to build.

## Quick start

```sh
make build
SIGNAL_CLI_ACCOUNT=+12345678901 ./bin/signal-local-web
# open http://127.0.0.1:8080
```

Register and verify (first run):

1. Start the server **without** `SIGNAL_CLI_ACCOUNT` (or with the number
   you will use), open the page, and use the setup panel to register the
   number and enter the SMS verification PIN. The server calls
   `signal-cli register --number <number>` and `signal-cli verify <pin>`.
2. Set `SIGNAL_CLI_ACCOUNT` to that number and restart. The poller then
   runs and the UI can send/receive.

See [docs/signal-cli.md](docs/signal-cli.md) for the exact commands the
server invokes and troubleshooting.

## Configuration

All settings come from environment variables (see `.env.example`):

| Variable | Default | Meaning |
|---|---|---|
| `SIGNAL_WEB_ADDR` | `127.0.0.1:8080` | Bind address; must be loopback. |
| `SIGNAL_CLI_CMD` | `flatpak run org.asamk.SignalCli signal-cli` | signal-cli invocation prefix (whitespace-split). `SIGNAL_CLI_BIN` sets a single binary instead. |
| `SIGNAL_CLI_ACCOUNT` | _(empty)_ | Your E.164 number, e.g. `+12345678901`. |
| `SIGNAL_CLI_DATA_DIR` | _(empty)_ | Optional `--data-dir` for signal-cli. |
| `SIGNAL_CLI_HTTP_ADDR` | `127.0.0.1:7584` | signal-cli daemon `--http` address (must be loopback). |
| `SIGNAL_CLI_START_DAEMON` | `1` | Auto-start the daemon; set `0` to run it yourself. |
| `SIGNAL_CLI_TIMEOUT` | `30s` | RPC / CLI timeout. |
| `SIGNAL_DATA_DIR` | `./data` | Where `messages.json` is written. |
| `SIGNAL_WEB_TOKEN` | _(empty)_ | If set, API calls need `Authorization: Bearer <token>`. The UI does not send it automatically — use it only for scripted API access. |

## API

| Route | Method | Purpose |
|---|---|---|
| `/api/health` | GET | `{status:"ok"}` |
| `/api/status` | GET | Account, signal-cli availability, poll interval. |
| `/api/register` | POST | `{number}` — register with signal-cli. |
| `/api/verify` | POST | `{pin}` — verify the configured account. |
| `/api/devices` | GET | `signal-cli list-devices`. |
| `/api/conversations` | GET | Derived conversation list. |
| `/api/messages?recipient=<E.164>` | GET | Thread for one peer. |
| `/api/send` | POST | `{recipient, text}` — send via signal-cli. |
| `/api/events` | GET | SSE "refresh" hint when new messages arrive. |

## Development

```sh
make check   # vet + tests + build
make run     # go run ./cmd/server
```

Layout:

```
cmd/server/main.go        entry point
internal/config/         env parsing + loopback validation
internal/signal/        signal-cli daemon (JSON-RPC/SSE) + CLI register/verify
internal/store/         in-memory + JSON-file message store
internal/web/           HTTP API, SSE, embedded UI (static/)
docs/                   architecture, signal-cli setup, security
```

## Limitations (v0.1)

- Text messages only: no media, reactions, typing indicators, or group
  chats yet.
- Incoming messages arrive via the daemon's SSE feed, so a running
  daemon is required (`SIGNAL_CLI_START_DAEMON=1` starts one).
- No multi-user / remote access by design. See [docs/security.md](docs/security.md).

## Docs

- [docs/architecture.md](docs/architecture.md) — design and data flow.
- [docs/signal-cli.md](docs/signal-cli.md) — registration, commands, troubleshooting.
- [docs/security.md](docs/security.md) — localhost-only model and hardening.
