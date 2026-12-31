# signal-cli integration

## Which signal-cli?

It is installed via **Flatpak** (system):

```
AsamK  org.asamk.SignalCli  0.14.11  stable  system
```

There is no `signal-cli` on `PATH`; the correct invocation is

```sh
flatpak run org.asamk.SignalCli signal-cli …
```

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
   (`flatpak run org.asamk.SignalCli signal-cli -a <account> daemon
   --http 127.0.0.1:7584 --no-receive-stdout`) and waits for
   `/api/v1/check`.
2. Sends via JSON-RPC `send` (`params: {recipient:[...], message}`) and
   lists devices via `listDevices`.
3. Receives via the daemon's `/api/v1/events` SSE feed — no polling,
   no `receive` subprocesses. Event data is
   `{"account":…, "envelope":{sourceNumber, timestamp,
   dataMessage:{message,…}}}`; only data messages with a body are stored.
4. Registers/verifies via the CLI subprocess only (single-account
   daemons do not offer these via JSON-RPC):
   `signal-cli -a <number> register` and
   `signal-cli -a <account> verify <code>`.

Set `"start_daemon": false` in `~/.signal/settings.json` to run the
daemon yourself instead: `signal-cli -a <account> daemon --http 127.0.0.1:7584`.

## First-time setup

```sh
# 1. Register via the UI (POST /api/register) or manually:
flatpak run org.asamk.SignalCli signal-cli -a +12345678901 register

# 2. Verify with the SMS code (UI POST /api/verify, or manually):
flatpak run org.asamk.SignalCli signal-cli -a +12345678901 verify 123456

# 3. Set "account" to "+12345678901" in ~/.signal/settings.json, then
#    run the web server; it starts the daemon:
./bin/signal-local-web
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
