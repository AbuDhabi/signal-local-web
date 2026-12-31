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
   The default `cli_command` in settings is
   `flatpak run org.asamk.SignalCli signal-cli`; change it in
   `~/.signal/settings.json` for a plain binary. See
   [docs/signal-cli.md](docs/signal-cli.md).
2. Go 1.18+ to build.

## Quick start

```sh
make build
./bin/signal-local-web
# open http://127.0.0.1:8080
```

On first run the server creates `~/.signal/settings.json` with defaults
(if `~/.signal` or the file does not exist). Set `"account"` in that
file to your E.164 number (e.g. `"+12345678901"`) and restart before
sending/receiving.

Register and verify (first run):

1. Start the server with `"account"` unset (or set to the number you
   will use), open the page, and use the setup panel to register the
   number and enter the SMS verification PIN. The server calls
   `signal-cli -a <number> register` and `signal-cli -a <account> verify <pin>`.
2. Set `"account"` in `~/.signal/settings.json` to that number and
   restart. The daemon then starts and the UI can send/receive.

See [docs/signal-cli.md](docs/signal-cli.md) for the exact commands the
server invokes and troubleshooting.

## Configuration

All settings live in `~/.signal/settings.json`. On first run the server
creates the file (and `~/.signal` if needed) with defaults; any keys
missing from an existing file fall back to the defaults. See
`settings.example.json` for the format:

| Key | Default | Meaning |
|---|---|---|
| `web_addr` | `127.0.0.1:8080` | Bind address; must be loopback. |
| `cli_command` | `flatpak run org.asamk.SignalCli signal-cli` | signal-cli invocation prefix (whitespace-split, no quoting). Use e.g. `"signal-cli"` for a plain binary install. |
| `account` | _(empty)_ | Your E.164 number, e.g. `"+12345678901"`. |
| `cli_data_dir` | _(empty)_ | Optional `--data-dir` for signal-cli. |
| `cli_http_addr` | `127.0.0.1:7584` | signal-cli daemon `--http` address (must be loopback). |
| `start_daemon` | `true` | Auto-start the daemon; set `false` to run it yourself. |
| `cli_timeout` | `30s` | RPC / CLI timeout (Go duration). |
| `data_dir` | `./data` | Where `messages.json` is written. |
| `web_token` | _(empty)_ | If set, API calls need `Authorization: Bearer <token>`. The UI does not send it automatically — use it only for scripted API access. |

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
internal/config/         ~/.signal/settings.json loading + loopback validation
internal/signal/        signal-cli daemon (JSON-RPC/SSE) + CLI register/verify
internal/store/         in-memory + JSON-file message store
internal/web/           HTTP API, SSE, embedded UI (static/)
docs/                   architecture, signal-cli setup, security
```

## Limitations (v0.1)

- Text messages only: no media, reactions, typing indicators, or group
  chats yet.
- Incoming messages arrive via the daemon's SSE feed, so a running
  daemon is required (`"start_daemon": true` starts one).
- No multi-user / remote access by design. See [docs/security.md](docs/security.md).

## Docs

- [docs/architecture.md](docs/architecture.md) — design and data flow.
- [docs/signal-cli.md](docs/signal-cli.md) — registration, commands, troubleshooting.
- [docs/security.md](docs/security.md) — localhost-only model and hardening.
