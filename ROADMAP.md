# Roadmap: from prototype to a usable Signal web client

This is a work plan for a coding agent. Goal: a local web UI that covers the
basic features and rough feel of Signal Desktop. Work through the steps in
order. One step = one small, working, committed change.

**Status: all phases are implemented, but a review found serious problems. The
current work is in [FIXES.md](FIXES.md).** This file stays as the reference for
the rules (section 1) and signal-cli facts (section 2).

When this plan was written, linking a device by QR code, starting the signal-cli
daemon, sending a text to a phone number and showing plain incoming texts
worked. Everything else was missing or rough.

---

## 1. Rules that do not change

- **Web UI on localhost only.** Never bind or accept anything but loopback.
- **Go 1.18, standard library only.** `go.mod` stays at `go 1.18` with no
  dependencies. See the "not in Go 1.18" list below.
- **Frontend is plain HTML, CSS and JavaScript**, embedded in the binary. No
  npm, framework, build step, CDN or external assets.
- **signal-cli does all Signal work**, through its HTTP daemon. Installed as
  the Flatpak `org.asamk.SignalCli` 0.14.11, run with
  `flatpak run org.asamk.SignalCli`. There is no `signal-cli` on `PATH`.
- **Settings** live in `~/.signal/settings.json`; **app data** in `data_dir`
  (`./data`, gitignored).
- **Keep the package layout**: `config`, `signal` (talks to signal-cli),
  `store` (saved state), `web` (HTTP + UI).
- Message content is only ever put in the page with `textContent`, never
  `innerHTML`.

### Not in Go 1.18 (do not use)

`slices`, `maps`, `log/slog`, `cmp`, built-in `min`/`max`/`clear`,
`errors.Join`, `context.WithoutCancel`, `sync.OnceFunc`, `atomic.Int64` and
friends, `http.MaxBytesError`, `http.ResponseController`,
`http.CrossOriginProtection`, and method or wildcard patterns in
`http.ServeMux` (`"GET /x/{id}"`). `embed`, generics, `any` and `strings.Cut`
are fine.

Loop variables are shared between iterations in 1.18. Copy them (`x := x`)
before using them in a goroutine or closure.

### Safety with the real account

- Send test messages only to **Note to Self**, or to a contact the user named
  for testing. Never to anyone else.
- Never run `register`, `unregister`, `deleteLocalAccountData`,
  `removeDevice`, or group changes on the real account without asking.
- Never commit `data/`, settings, real phone numbers, or real message content.
  In tests use numbers like `+12025550101` and made-up UUIDs.

### How to work

1. Read the step, then the code it touches.
2. Make the smallest change that meets "Done when".
3. Add or extend a test for any parsing, storage or security logic. Pure
   layout work does not need one.
4. Run `make check`. For UI work, also look at the page in a browser.
5. Update the docs if behaviour changed, then commit.

If reality differs from this document (a field is named differently, a call
fails), trust reality, note it in `docs/signal-cli.md`, and carry on. If a step
is still stuck after a few honest attempts, stop and tell the user.

---

## 2. signal-cli cheat sheet (0.14.11)

Checked against the 0.14.11 source. If there is a `../signal-cli` checkout, its
`man/` folder and `src/main/java/org/asamk/signal/json/` are the reference.

### Endpoints

- `GET /api/v1/check`: 200 when up.
- `POST /api/v1/rpc`: JSON-RPC. Needs `Content-Type: application/json`.
- `GET /api/v1/events`: Server-Sent Events. Each event has an `id`. The daemon
  keeps the last 1000 events. With a `Last-Event-ID` header it replays what
  came after that id; an **unknown** id replays everything it has kept; **no**
  header replays nothing.

To see real events, run `curl -N http://127.0.0.1:7584/api/v1/events` while
someone uses the phone. Do this whenever unsure about a format.

### Incoming envelope

`{"account": …, "envelope": {…}}`. The envelope has `sourceNumber` (may be
null), `sourceUuid`, `sourceName`, `timestamp`, and at most one of:

| Field | Meaning |
|---|---|
| `dataMessage` | A message, reaction or delete from someone else |
| `editMessage` | `{targetSentTimestamp, dataMessage}` |
| `syncMessage.sentMessage` | Something **you** sent from another device. `destinationUuid` / `destinationNumber`, plus the `dataMessage` fields inline, or an `editMessage` |
| `syncMessage.readMessages` | `[{senderUuid, timestamp}]`: read on another device |
| `receiptMessage` | `{isDelivery, isRead, isViewed, timestamps: […]}` |
| `typingMessage` | `{action: "STARTED"/"STOPPED", timestamp, groupId?}` |

Useful `dataMessage` fields: `timestamp`, `message`, `groupInfo.groupId`,
`groupInfo.type` (`DELIVER` or `UPDATE`), `expiresInSeconds`,
`isExpirationUpdate`, `viewOnce`, `attachments[]` (`id`, `contentType`,
`filename`, `size`, `width`, `height`, `isVoiceNote`), `quote` (`id` is the
quoted timestamp, `authorUuid`, `text`), `reaction` (`emoji`,
`targetAuthorUuid`, `targetSentTimestamp`, `isRemove`),
`remoteDelete.targetTimestamp`, `mentions[]` (`uuid`, `start`, `length`),
`textStyles[]` (`style`, `start`, `length`), `previews[]`, `sticker`. Style
names are in capitals: `BOLD`, `ITALIC`, `STRIKETHROUGH`, `MONOSPACE`,
`SPOILER`.

Calls arrive as an envelope with `callMessage`, several per call. Only the one
with `offerMessage` (`type`: `AUDIO_CALL` or `VIDEO_CALL`) starts a call.

### Calls

Address a chat with **one** of: `recipient: ["<uuid>"]`, `groupId: "<base64>"`,
or `noteToSelf: true`.

| Method | Parameters besides the address |
|---|---|
| `send` | `message`, `attachments: […]`, `timestamp`, `quoteTimestamp`, `quoteAuthor`, `quoteMessage`, `editTimestamp` |
| `sendReaction` | `emoji`, `targetAuthor`, `targetTimestamp`, `remove` |
| `remoteDelete` | `targetTimestamp` |
| `sendReceipt` | `recipient` (one string, the message's author), `targetTimestamp: […]`, `type: "read"` |
| `sendTyping` | `stop: true` to stop. No `noteToSelf` |
| `listContacts` | `allRecipients: true` to include people known only from groups. `messageExpirationTime` is the chat's disappearing timer; `listGroups` has it too |
| `listGroups` | none |
| `getUserStatus` | `recipient: ["+…"]`; returns a **list** of `{recipient, number, uuid, isRegistered}`. Asks Signal's servers and is rate limited, so remember the answer |
| `getAttachment` | `id`, plus `recipient` or `groupId`; returns `{data: "<base64>"}` |
| `getAvatar` | one of `contact`, `profile`, `groupId`; returns `{data}`, or the error "Could not find avatar". Most people only have a `profile` one |
| `sendSyncRequest` | none; asks the phone for contacts and groups |

### Things that catch people out

- **People are identified by UUID.** Phone numbers are often missing.
- **A message is identified by its author's UUID plus its timestamp.** Quotes,
  reactions, edits, deletes and receipts all point at messages this way.
- `send` accepts a `timestamp` chosen by us (not combined with
  `editTimestamp`). It must be strictly in the past, so use "now" minus a few
  milliseconds, and never the same value twice. This way the message id is
  known before sending. An edit gets its timestamp from the daemon: read it from
  the `send` result.
- The daemon does not echo back what we send ourselves. Store it on send.
- `mentions` and `textStyles` positions count UTF-16 units, which is what
  JavaScript string indexes use. Apply them in the browser, not in Go.
- The Flatpak can read files under the home folder but not `/tmp`. Send
  attachments as `data:<type>;filename=<name>;base64,<data>`, with the name
  URL-escaped. An unescaped comma corrupts the file.
- `send` applies the chat's disappearing timer by itself.
- On the command line, `--captcha` comes after `register`.
- A linked device gets no old messages. History starts when it was linked.

---

## 3. Phase 0: get set up

**0.1 Check the machine.** Run `go version`,
`flatpak run org.asamk.SignalCli --version` and `make check`. Read the README
and `docs/`.
*Done when:* tests pass and the versions match section 1 (or the user knows
they do not).

**0.2 Fake daemon for development.** Add `cmd/fakedaemon`: a small program that
answers `/check`, `/rpc` (canned contacts, groups, `send` and so on, logging
each call) and `/events`, plus a `POST /inject` that pushes any envelope to
connected clients. Run the app against it with a throwaway home folder, whose
settings use other ports and `"start_daemon": false`:
`HOME=<some temp folder> ./bin/signal-local-web`.
*Done when:* an injected message shows up in the browser with no real account
involved. Write the commands in the README. Extend the fake as later steps need
it.

**0.3 Remove real-looking phone numbers** from the test files; use
`+120255501xx`.

---

## 4. Phase 1: fix the foundations

These are existing defects. Do them before adding features.

**1.1 Block cross-site requests.** Any website open in the user's browser can
currently POST to `/api/send` and send Signal messages. In the middleware,
reject `/api/` requests whose `Origin` header is present and is not this server
itself, or whose `Sec-Fetch-Site` is present and is neither `same-origin` nor
`none`. Also require `Content-Type: application/json` on JSON POSTs, and limit
the body size.
*Done when:* a test shows a foreign `Origin` gets 403, and the UI still works.

**1.2 Stop losing events.** The event stream shares an HTTP client whose
timeout cuts the connection every 30 seconds, and the first connection sends no
`Last-Event-ID`, so messages arriving in the gaps are lost. Use a client
without an overall timeout for the stream, and always send `Last-Event-ID`,
starting with `0`. Replays then happen, so handling the same event twice must
be harmless. Reconnect if nothing arrives for about a minute (the daemon sends
a keep-alive every 15 seconds).
*Done when:* the stream stays open for minutes, and a message injected before
the app connects still appears.

**1.3 Stop the daemon properly.** Killing `flatpak run` leaves the real
signal-cli running in the background, holding the port and the account. When
the command starts with `flatpak run`, insert `--die-with-parent` after `run`,
for both the daemon and `link`.
*Done when:* after stopping the app with Ctrl+C, and also after `kill -9`, no
signal-cli process is left.

**1.4 Look after the daemon.** Start it in the background so the page loads at
once. Notice when it exits later, update the reported state, and restart it
with a growing delay. Add `--ignore-stories` to its arguments.
*Done when:* killing the daemon shows a "disconnected" state that recovers by
itself.

**1.5 No manual restart after linking.** When linking succeeds, save the
account to `settings.json`, start the daemon and event stream, and move the UI
on. Do the same after `verify`, which should use the number just registered.
Give registration an optional captcha field, since Signal usually demands one
(signal-cli's error message explains how to get it).
*Done when:* a fresh start goes from QR code to chat list without editing
files.

---

## 5. Phase 2: a proper data model

**2.1 Typed envelopes.** Replace the text-only parser with Go structs for the
envelope in section 2, and pass whole envelopes to the handler. Unknown fields
and kinds are ignored, never an error.
*Done when:* a table test parses one sample of each kind.

**2.2 Chats and message ids.** Settle on:

- Chat id: the other person's UUID, or `group:<base64 group id>`. Your own UUID
  is "Note to Self". Get your UUID with `getUserStatus` on your own number.
- Message id: `<author uuid>:<timestamp>`.
- Message: chat id, author, timestamp, text, status, plus optional quote,
  attachments, reactions, edit times, deleted flag, expiry.

Group ids contain `/` and `+`, so pass chat ids as query parameters or in JSON,
never in the path.
*Done when:* the store and API use these ids throughout and the phone number
checks on chat ids are gone.

**2.3 Rework the store.** It needs to find a message by id, update it, and keep
per-chat state (last read, muted, pinned, archived, draft). Keep the
write-to-temp-then-rename JSON file, and report write errors instead of
dropping them. The existing file only holds test messages: rename it to `.bak`
rather than migrating it.
*Done when:* tests cover add, duplicate, update and reload from disk.

**2.4 One function that applies an envelope.** All incoming events go through a
single place that turns an envelope into store changes. Cover:

- direct messages and **group messages** (today these wrongly land in the
  sender's private chat);
- **messages you sent from your phone** (`syncMessage.sentMessage`), including
  Note to Self.

Later steps add more cases here.
*Done when:* tests cover each case, and messages typed on the phone show up in
the right chat.

**2.5 Contacts and groups.** Load `listContacts` (all recipients) and
`listGroups` when the daemon comes up; reload on a contacts or groups sync
event, a group `UPDATE`, or an unknown sender. If contacts come back empty,
call `sendSyncRequest` once. Name to show: nickname, contact name, profile
name, phone number, then "Unknown".
*Done when:* `/api/conversations` returns names, chat type and last message.

**2.6 Sending.** `/api/send` takes a chat id. Choose the timestamp, store the
message as "sending", call `send`, then mark it "sent" or "failed". Raise the
text limit to 64 KB.
*Done when:* sending works to a person, a group and Note to Self; a failure is
kept and shown rather than lost.

---

## 6. Phase 3: make it look and feel like Signal Desktop

**3.1 Split the frontend** into a few ES modules (`<script type="module">`):
API calls, chat list, message view, composer, setup. The content security
policy already allows this.

**3.2 Layout.** Full-height two-pane window: chat list about 320 px on the
left, open chat on the right with a header, a scrolling message area and a
composer at the bottom. Setup becomes its own full screen, shown only when no
account is linked. On narrow screens show one pane at a time.

**3.3 Theme.** Colours as CSS variables, light and dark following the system
setting. System font, Signal-like blue for own messages, neutral grey for
others.

**3.4 Chat list.** Each row: round avatar (initials on a colour derived from
the chat id), name, one-line preview, short time ("5m", "Tue", "3 Jan"), unread
badge. Newest first, selected row highlighted, filter box on top.

**3.5 Message view.** Rounded bubbles, own on the right, others on the left.
Group consecutive messages from one person; show author name and avatar in
groups. Date separators, small time in the bubble, line breaks kept, web links
clickable (`http`/`https` only, `rel="noopener noreferrer"`, new tab).

**3.6 Scrolling.** Open at the newest message, or the first unread. Stay at the
bottom when new messages arrive only if already there; otherwise show a "jump
to newest" button. Load the last 100 messages or so, and older ones on
scrolling up.

**3.7 Composer.** Text box that grows with content. Enter sends, Shift+Enter
adds a line (ignore Enter while an input method is composing). Unsent text is
remembered per chat.

**3.8 Live updates.** Make the app's own event stream say *which chat* changed,
so the UI refreshes only that part and does not flicker, lose scroll position
or clear the composer. Refresh everything after a reconnect. Show a slim banner
while the daemon is down.

**3.9 New chat.** A "new chat" button opens a searchable contact list. A typed
phone number is looked up with `getUserStatus`; say so if it is not on Signal.

*Done when (whole phase):* side by side with Signal Desktop, the structure is
recognisably the same, and a normal text conversation is comfortable.

---

## 7. Phase 4: messaging features

Each step covers receiving (in the function from step 2.4), sending where it
applies, and display. Things done on the phone should show up here too.

Edits give a message extra timestamps, and other events may point at any of
them, so look up a target by its original **or** any edit timestamp. Ignore
events whose target is unknown.

**4.1 Unread and read.** Count unread per chat. Opening a chat while the window
is focused marks it read and calls `sendReceipt`, one call per author. Clear
unread on `syncMessage.readMessages`. A failed receipt is only logged.

**4.2 Delivery status.** Own messages show sending, sent, delivered, read or
failed (with retry). Status never goes backwards. In groups, show the furthest
status any member reached.

**4.3 Typing indicator.** Show animated dots; clear on `STOPPED`, on a new
message, or after 15 seconds. Do not store it, and ignore stale replayed ones.
While the user types, send at most one every 10 seconds, and a stop on send or
clear.

**4.4 Receiving attachments.** Add an endpoint that fetches an attachment
belonging to a stored message through `getAttachment`. Show images inline (use
width and height to reserve space, click to enlarge), players for audio and
video, and a download row for the rest.
**Security:** attachments come from other people. Serve only common raster
image, audio and video types inline; send everything else, especially HTML and
SVG, as a download with `Content-Disposition: attachment`.

**4.5 Sending attachments.** File button, drag and drop, and paste, with a
removable preview before sending. Upload to the server and pass on as a data
URI. Keep our own copy under `data_dir`, because `send` returns no attachment
id. Limit 100 MB, with a longer timeout than normal calls. Previews need
`blob:` allowed for images and media in the content security policy.

**4.6 Replies.** A reply action puts a quote above the composer. Show quotes in
bubbles; clicking one scrolls to the original when we have it.

**4.7 Reactions.** Hover action with six common emoji and a text field for any
other. Show counts under the bubble. One reaction per person per message: a new
one replaces the old; clicking your own removes it.

**4.8 Edit and delete.** Edit your own messages (`editTimestamp` is the
timestamp of the *latest* version) and show an "edited" label. "Delete for
everyone" uses `remoteDelete` and leaves "This message was deleted"; accept
deletes only from the message's author. "Delete for me" is local only. Hide
edit and delete-for-everyone after 24 hours. Confirm before deleting.

**4.9 Disappearing messages.** Respect `expiresInSeconds`: own messages count
from sending, others from being read. Remove expired messages and our copies of
their attachments from disk, including at startup. Show a small timer icon and
a line when the setting changes.

**4.10 Formatting.** Show bold, italic, strikethrough, monospace and spoiler,
and replace mention placeholders with names. Build DOM nodes; no `innerHTML`.

**4.11 Everything else.** Stickers, view-once media, calls, polls, payments and
shared contacts get a plain placeholder such as "Sticker" or "Unsupported
message, see your phone". Never drop a message silently.

**4.12 Notifications.** Unread total in the page title. Browser notifications
for new messages when the page is not focused, after the user turns them on;
clicking opens the chat. None for muted chats or replayed old messages.

---

## 8. Phase 5: managing chats

Do these in any order, or stop here if the user is happy.

**5.1 Avatars** through `getAvatar`, cached, falling back to initials.
**5.2 Details panel** from the chat header: name, number, about text; for
groups the description and members.
**5.3 Pin, mute, archive** (local only), with an "Archived" section.
**5.4 Block and unblock**, with confirmation.
**5.5 Groups:** create, rename, add members, leave (`updateGroup`,
`quitGroup`). Try only on a test group the user made.
**5.6 Search** in message text, with results that jump to the message.
**5.7 Settings screen:** linked devices (read only), theme, notifications.
**5.8 Keyboard and accessibility:** Escape closes panels, a shortcut for
search, arrow keys in the chat list, visible focus, labels on icon buttons.

---

## 9. Left out on purpose

Voice and video calls, stories, payments, sticker pack management, importing
old history, several accounts at once, access from other machines, a database.
The single JSON file is rewritten on every change; if that becomes noticeably
slow, tell the user before replacing it.

## 10. Final check

With the real account, and the phone at hand:

- [ ] Fresh start, link, chat list appears with names.
- [ ] Note to Self works in both directions, text and image.
- [ ] A group message lands in the group, and a reply goes to the group.
- [ ] A message sent from the phone appears; reading on the phone clears unread.
- [ ] Reply, reaction, edit and delete each work in both directions.
- [ ] Restarting the app loses nothing and duplicates nothing.
- [ ] Nothing is left running after exit.
- [ ] `make check` passes with Go 1.18; README and `docs/` match reality.
