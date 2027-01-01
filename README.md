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
  in `data/messages.json` (each only once); sends via JSON-RPC.
  `link` / `register` / `verify` use the signal-cli CLI subprocess.
- Serves an embedded single-page UI (no build step, no CDN, no external
  assets) plus a small JSON API.
- Uses only the Go standard library — no third-party dependencies.

## Prerequisites

1. `signal-cli` installed via Flatpak (`org.asamk.SignalCli` 0.14.11).
   The default `cli_command` in settings is
   `flatpak run org.asamk.SignalCli`; change it in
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
file to your E.164 number (e.g. `"+12025550101"`) — or link/verify
below, which saves it for you.

Setup (first run):

- **Existing account (phone / Signal Desktop): use Link.** Start the
  server with `"account"` unset, open the page, and use the Link form:
  the server runs `signal-cli link`, shows a QR code, and waits for you
  to scan it with the Signal app on your phone.
  Do **not** SMS-register a number that is already registered.
- **New number only:** open "I have a new number", register it, then enter
  the code from the text message. The server calls `signal-cli -a <number> register`
  and `signal-cli -a <account> verify <pin>`.

When linking (or verifying) succeeds, the server saves `"account"`
to `~/.signal/settings.json` itself and starts the daemon and event
feed — no restart needed. Register accepts an optional captcha token
if Signal demands one. If the phone has removed this device, use
"Link again" in the settings; the messages stored here stay.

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
| `cli_command` | `flatpak run org.asamk.SignalCli` | signal-cli invocation prefix (whitespace-split, no quoting). Use e.g. `"signal-cli"` for a plain binary install. |
| `account` | _(empty)_ | Your E.164 number, e.g. `"+12025550101"`. |
| `cli_data_dir` | _(empty)_ | Optional `--data-dir` for signal-cli. |
| `cli_http_addr` | `127.0.0.1:7584` | signal-cli daemon `--http` address (must be loopback). |
| `start_daemon` | `true` | Auto-start the daemon; set `false` to run it yourself. |
| `cli_timeout` | `30s` | RPC / CLI timeout (Go duration). |
| `data_dir` | `./data` | Where `messages.json` and sent files (`attachments/`) are kept. |
| `web_token` | _(empty)_ | If set, API calls need `Authorization: Bearer <token>`. The page cannot send it and does not work while it is set — use it only for scripted API access. |

## API

Bodies are JSON and unknown fields are refused. Errors are
`{"error": "…"}` with a 4xx or 5xx status.

| Route | Method | Purpose |
|---|---|---|
| `/api/health` | GET | `{status:"ok"}` |
| `/api/status` | GET | Account, own UUID, signal-cli command and address, daemon state and details, data file. |
| `/api/link` | POST | `{name}` — start `signal-cli link` for an existing account; returns `{uri, qr}` (the QR code as SVG). |
| `/api/link/status` | GET | Link progress: `state` is `linking`, `linked` or `failed`. |
| `/api/link/cancel` | POST | End a link attempt. The daemon is stopped while one runs. |
| `/api/register` | POST | `{number, captcha?}` — register a new number. |
| `/api/verify` | POST | `{pin}` — verify the number just registered. |
| `/api/devices` | GET | The account's linked devices. |
| `/api/conversations` | GET | Chat list with names, flags, unread count and a ready-made preview; pinned first, archived last. |
| `/api/messages` | GET | `?chat_id=` (UUID, or `group:<base64 id>`; the own UUID is Note to Self) with `&limit=` (newest), `&before=` (older page) or `&from=` (everything from a timestamp on). |
| `/api/chat-details` | GET | `?chat_id=` — name, number, about text, members, flags, timer, draft. |
| `/api/chat-state` | POST | `?chat_id=` `{draft?, muted?, pinned?, archived?}` — change what is kept only here; returns the details. |
| `/api/contacts`, `/api/groups` | GET | Everyone and every group that signal-cli knows. |
| `/api/user-status` | GET | `?number=` — whether a phone number uses Signal, and its UUID. |
| `/api/send` | POST | `{chat_id, text?, attachments?, quote_id?}` — stored as `sending`, then `sent` or `failed`. Attachments are names from `/api/upload`. When signal-cli refuses, the answer is 502 with `stored: true`. |
| `/api/retry` | POST | `{message_id}` — send a failed message again, complete and with the same timestamp. |
| `/api/upload` | POST | multipart `file` (at most 100 MB) — returns its `filename` for `/api/send`. |
| `/api/edit` | POST | `{message_id, text}` — edit an own message (24 hours). |
| `/api/delete` | POST | `{message_id, scope}` — `everyone` (own messages, 24 hours) or `me` (any message, only here). |
| `/api/react` | POST | `{message_id, emoji}` — react; an empty emoji removes the reaction. |
| `/api/read` | POST | `{chat_id}` — mark read; sends one read receipt per author. |
| `/api/typing` | POST | `{chat_id, stop}` — typing indicator. |
| `/api/block` | POST | `{chat_id, blocked}` — returns the details. |
| `/api/group` | POST | `{action, chat_id?, name?, members?}` — `create`, `rename`, `add` or `leave`; returns the details. |
| `/api/search` | GET | `?q=` — messages in all chats that contain the text. |
| `/api/attachment` | GET | `?message_id=&index=` — common image, audio and video types are shown inline, everything else is a download. |
| `/api/avatar` | GET | `?chat_id=` — profile or group picture; 204 when there is none, or none yet (then a `picture` event follows). |
| `/api/events` | GET | SSE for the page: `{kind, chat_id, …}` with kind `chat`, `names`, `picture`, `status` or `typing`. No message text. |

## Development

```sh
make check   # gofmt, vet, tests, build (server and fake daemon)
go test -race ./...   # needs cgo
make run     # go run ./cmd/server
```

### Fake daemon (no real account)

`cmd/fakedaemon` mimics the signal-cli HTTP daemon — `/api/v1/check`,
`/api/v1/rpc` (answers shaped like signal-cli 0.14.11, with made-up
contacts, groups and devices; every call is logged),
`/api/v1/events` (SSE with `Last-Event-ID` replay) — plus `POST /inject`,
which pushes any envelope to connected clients, and `POST /fault`, which
makes calls slow or fail. Run it against a throwaway
home folder, on different ports, with `"start_daemon": false`:

```sh
# Terminal 1 — fake daemon:
go run ./cmd/fakedaemon -addr 127.0.0.1:7590

# Terminal 2 — app against it (throwaway HOME; remove afterwards):
FAKE_HOME="$(pwd)/.fake-home"
mkdir -p "$FAKE_HOME/.signal" "$FAKE_HOME/data"
cat > "$FAKE_HOME/.signal/settings.json" <<EOF
{
  "web_addr": "127.0.0.1:8081",
  "account": "+12025550101",
  "cli_http_addr": "127.0.0.1:7590",
  "start_daemon": false,
  "data_dir": "$FAKE_HOME/data"
}
EOF
HOME="$FAKE_HOME" ./bin/signal-local-web
# open http://127.0.0.1:8081
```

Then inject a message (a bare envelope is wrapped with the fake account):

```sh
curl -X POST http://127.0.0.1:7590/inject -H 'Content-Type: application/json' \
  -d '{"sourceNumber":"+12025550102","sourceUuid":"22222222-2222-2222-2222-222222222222","timestamp":1700000000000,"dataMessage":{"timestamp":1700000000000,"message":"hello from fake"}}'
```

It should appear in the browser with no real account involved. Sending
from the UI calls the fake daemon's `send` and is logged there.

To see what the app does when signal-cli is slow or refuses, set a fault for
a method. `delay` and `error` are both optional; `{}` clears all faults:

```sh
curl -X POST http://127.0.0.1:7590/fault -d '{"method":"send","delay":"1s","error":"no network"}'
curl -X POST http://127.0.0.1:7590/fault -d '{}'
```

Layout:

```
cmd/server/main.go        entry point
internal/config/         ~/.signal/settings.json loading + loopback validation
internal/signal/        signal-cli daemon (JSON-RPC/SSE) + CLI register/verify
internal/store/         in-memory + JSON-file message store
internal/web/           HTTP API and SSE: server.go (setup, routes, events),
                        directory.go (names, groups), messages.go, files.go
internal/web/static/    the page: index.html, styles.css, js/*.js
docs/                   architecture, signal-cli setup, security
```

## Limitations

- No voice/video calls, stories, sticker-pack management, payment
  sending, or history import; polls, payments and calls are shown as
  placeholders. Group chats and messages sent from the phone are
  stored in the right chat.
- Incoming messages arrive via the daemon's SSE feed, so a running
  daemon is required (`"start_daemon": true` starts one).
- No multi-user / remote access by design. See [docs/security.md](docs/security.md).

## Docs

- [docs/architecture.md](docs/architecture.md) — design and data flow.
- [docs/signal-cli.md](docs/signal-cli.md) — registration, commands, troubleshooting.
- [docs/security.md](docs/security.md) — localhost-only model and hardening.
