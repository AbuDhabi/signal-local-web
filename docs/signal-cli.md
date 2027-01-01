# signal-cli integration

## Which signal-cli?

It is installed via **Flatpak** (system):

```
AsamK  org.asamk.SignalCli  0.14.11  stable  system
```

There is no `signal-cli` on `PATH`; the correct invocation is

```sh
flatpak run org.asamk.SignalCli …
```

Do **not** add `signal-cli` after the app ID: the Flatpak metadata
sets `command=signal-cli`, so `flatpak run org.asamk.SignalCli`
already launches it — an extra `signal-cli` token is parsed as an
invalid subcommand (`invalid choice: 'signal-cli'`).

The Flatpak manifest grants `--filesystem=home` and `--share=network`,
so the daemon and CLI share the host data dir
`~/.local/share/signal-cli` (no `--data-dir` needed unless you
override it). The `../signal-cli` checkout is a newer source copy
(`v0.14.12-SNAPSHOT`) — the installed Flatpak build is what this
server uses by default. Override `cli_command` in
`~/.signal/settings.json` (e.g. `"cli_command": "signal-cli"` for a
plain binary install).

## How this server uses it

signal-cli's current interface is **not** a `--json` CLI. It has:

- CLI commands (man/signal-cli.1.adoc): `register`, `verify`, `send`,
  `receive`, `listDevices`, … with `-a <account>`, `--data-dir`,
  and `-o json` for JSON output. There are **no** `--json` or
  `--store` flags, and `register` takes no `--number`.
- A **JSON-RPC daemon** (man/signal-cli-jsonrpc.5.adoc):
  `signal-cli -a <account> daemon --http <addr>` exposes
  `POST /api/v1/rpc`, `GET /api/v1/events` (SSE), `GET /api/v1/check`,
  and receives messages on start by default.

This server therefore:

1. Starts the daemon subprocess
   (`flatpak run org.asamk.SignalCli -a <account> daemon
   --http 127.0.0.1:7584 --no-receive-stdout --ignore-stories`) and waits
   for `/api/v1/check`.
2. Sends via JSON-RPC `send`, addressed by `recipient: [<uuid>]`,
   `groupId: <base64 id>` or `noteToSelf: true`; the other calls are listed
   below.
3. Receives via the daemon's `/api/v1/events` SSE feed — no polling,
   no `receive` subprocesses. Event data is
   `{"account":…, "envelope":{sourceNumber, sourceUuid, timestamp,
   dataMessage:{message,…}}}`. `syncMessage.sentMessage` unwraps the
   data-message fields inline (no nested `dataMessage` object); an
   edit arrives as a nested `editMessage`. All envelope kinds are
   decoded into typed structs and applied by one function.
4. Links / registers / verifies via the CLI subprocess only
   (single-account daemons do not offer these via JSON-RPC):
   `signal-cli link [-n <name>]` (no `-a`), `signal-cli -a <number> register
   [--captcha <token>]` and `signal-cli -a <account> verify <code>`.

Set `"start_daemon": false` in `~/.signal/settings.json` to run the
daemon yourself instead: `signal-cli -a <account> daemon --http 127.0.0.1:7584`.

## What the 0.14.11 daemon expects and answers

Checked against the v0.14.11 source. `cmd/fakedaemon` behaves the same way.
If the real daemon turns out to differ, trust the daemon, correct this list
and make the fake daemon follow.

- `getUserStatus` returns a list with one entry per number asked about. The
  `uuid` is `null` for someone who is not on Signal. Each call asks Signal's
  servers and is rate limited.
- `send` accepts a `timestamp` only if it is in the past. An edit takes
  `editTimestamp` (of the version being replaced) and must not have a
  `timestamp`; the new one is in the result, and the next edit points at it.
- `send` applies the chat's disappearing-message timer by itself. The value
  is `messageExpirationTime` in `listContacts` and `listGroups`.
- `sendReaction` needs the `emoji` also when removing a reaction.
- Attachments are sent as `data:<type>;filename=<name>;base64,<data>`. The
  name must be query-escaped: an unescaped comma would end the header.
- `getAvatar` has separate pictures for `contact`, `profile` and `groupId`.
  Most people have only a `profile` one. "Could not find avatar" means there
  is none; any other error may pass. For a `profile` it first refreshes a
  profile older than six hours from Signal's servers, which can take seconds.
- Style names in `textStyles` are in capitals. Offsets of styles and mentions
  count UTF-16 units, as JavaScript does.
- `readMessages` in a sync message names the author of each message, not the
  chat it is in.
- One call arrives as several `callMessage` events; only `offerMessage`
  starts a new one.
- Event ids are `<start time>-<number>`. With an id from an earlier run, the
  daemon replays everything it still has.
- The QR code of `link` is drawn white on black with half blocks: `▄` is a
  black upper half, `▀` a black lower half.

## First-time setup

**Existing account (phone / Signal Desktop): link, do not register.**
`link` adds this client as a linked device to the account you already
have; SMS `register` is for a brand-new number and must not be used
for a number that is already registered. Link prints a
`sgnl://linkdevice?uuid=…` URI (and a QR code in a terminal) and waits
for the phone to scan it. The server gives up after three minutes:

```sh
# Via the UI (POST /api/link, then poll /api/link/status), or manually:
flatpak run org.asamk.SignalCli link -n web
# Scan the QR / URI with the Signal app on your phone.
```

The server runs `link` under a pseudo-terminal (signal-cli only prints
the QR when it has a terminal) and converts its half-block QR output
to an SVG shown in the UI; the `sgnl://linkdevice` URI is also shown
as text. If a PTY is unavailable, only the URI is shown.

When the link succeeds, the server saves `"account"` (the
`Associated with:` number) to `~/.signal/settings.json` itself and
starts the daemon and event feed — no restart needed.

**New number only:** register and verify with SMS:

```sh
# 1. Register via the UI (POST /api/register) or manually:
flatpak run org.asamk.SignalCli -a +12025550101 register

# 2. Verify with the SMS code (UI POST /api/verify, or manually):
flatpak run org.asamk.SignalCli -a +12025550101 verify 123456

# Verify via the UI uses the just-registered number and saves it as
# "account" in ~/.signal/settings.json, then starts the daemon.
# Register takes an optional --captcha token when Signal demands one.
```

## Troubleshooting

- **"not found in PATH"** — the default `cli_command` starts with
  `flatpak`; if Flatpak itself is missing, install `org.asamk.SignalCli`
  from Flathub or set `cli_command` in settings to a plain binary.
- **Daemon not ready** — check the daemon's stderr (forwarded by the
  server) and `GET http://127.0.0.1:7584/api/v1/check`. The Flatpak
  build bundles its own JRE, so host Java version does not matter.
- **Send fails** — verify the account first; confirm
  `"account"` in settings matches the registered number exactly.
- **Wrong data dir** — if you run signal-cli manually, use the same
  `--data-dir` as `"cli_data_dir"` in settings.
