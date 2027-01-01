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
  the server runs `signal-cli link`, shows a `sgnl://linkdevice` URI,
  and waits for you to scan it with the Signal app on your phone.
  Do **not** SMS-register a number that is already registered.
- **New number only:** use the Register form, then enter the SMS
  verification PIN. The server calls `signal-cli -a <number> register`
  and `signal-cli -a <account> verify <pin>`.

When linking (or verifying) succeeds, the server saves `"account"`
to `~/.signal/settings.json` itself and starts the daemon and event
feed — no restart needed. Register accepts an optional captcha token
if Signal demands one.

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
| `data_dir` | `./data` | Where `messages.json` is written. |
| `web_token` | _(empty)_ | If set, API calls need `Authorization: Bearer <token>`. The UI does not send it automatically — use it only for scripted API access. |

## API

| Route | Method | Purpose |
|---|---|---|
| `/api/health` | GET | `{status:"ok"}` |
| `/api/status` | GET | Account, signal-cli availability, poll interval. |
| `/api/link` | POST | `{name}` — start `signal-cli link` for an existing account; returns the `sgnl://linkdevice` URI. |
| `/api/link/status` | GET | Link progress (`linking` / `linked` / `failed`). |
| `/api/register` | POST | `{number}` — register a new number with signal-cli. |
| `/api/verify` | POST | `{pin}` — verify the configured account. |
| `/api/devices` | GET | `signal-cli list-devices`. |
| `/api/conversations` | GET | Chat list with display names, chat type and last message. |
| `/api/messages?chat_id=<chat id>` | GET | Thread for one chat (UUID, `group:<base64 id>`, or own UUID for Note to Self). |
| `/api/send` | POST | `{chat_id, text?, attachments?, quote?}` — send via signal-cli with a chosen timestamp; stored as `sending`, then `sent` or `failed`. Attachments are uploaded filenames (see `/api/upload`). |
| `/api/upload` | POST | multipart `file` (≤ 100 MB) — stores the file under `data_dir/attachments` and returns its filename for `/api/send`. |
| `/api/read` | POST | `{chat_id}` — mark read; sends one read receipt per author. |
| `/api/typing` | POST | `{chat_id, stop}` — typing indicator. |
| `/api/attachment` | GET | `?message_id=&index=` — fetch an attachment via `getAttachment`; only common raster image/audio/video types are served inline, everything else is a download. |
| `/api/retry` | POST | `{chat_id, timestamp}` — resend a failed outgoing message with a fresh timestamp. |
| `/api/react` | POST | `{chat_id, author, timestamp, emoji, remove}` — send or remove a reaction. |
| `/api/edit` | POST | `{chat_id, timestamp, text}` — edit one of our messages (24 h limit). |
| `/api/delete` | POST | `{chat_id, timestamp, scope: "everyone"|"me"}` — delete for everyone (24 h limit) or locally only. |
| `/api/events` | GET | SSE "refresh" hint (and typing hints) when new messages arrive. |
| `/api/avatar` | GET | `?chat_id=` — avatar via `getAvatar` (cached; 404 when none). |
| `/api/chat-details` | GET | `?chat_id=` — contact/group details for the details panel. |
| `/api/block` | POST | `{chat_id, blocked}` — block/unblock a chat. |
| `/api/group` | POST | `{action: "create"|"rename"|"add"|"leave", group_id?, name?, members?}` — group management (test groups only). |
| `/api/search` | GET | `?q=` — search message text across all chats. |

## Development

```sh
make check   # vet + tests + build (server and fake daemon)
make run     # go run ./cmd/server
```

### Fake daemon (no real account)

`cmd/fakedaemon` mimics the signal-cli HTTP daemon — `/api/v1/check`,
`/api/v1/rpc` (canned contacts, groups and devices; every call is logged),
`/api/v1/events` (SSE with `Last-Event-ID` replay) — plus `POST /inject`,
which pushes any envelope to connected clients. Run it against a throwaway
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

Layout:

```
cmd/server/main.go        entry point
internal/config/         ~/.signal/settings.json loading + loopback validation
internal/signal/        signal-cli daemon (JSON-RPC/SSE) + CLI register/verify
internal/store/         in-memory + JSON-file message store
internal/web/           HTTP API, SSE, embedded UI (static/index.html,
                        styles.css, and js/*.js ES modules: api, state,
                        chatlist, messages, composer, setup, newchat,
                        details, chatflags, search, settings, app)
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
