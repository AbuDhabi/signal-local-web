# Fixes: make the finished roadmap work with real signal-cli

All phases of [ROADMAP.md](ROADMAP.md) are implemented, the code builds and the
tests pass. A review then ran the app against a mock that answers exactly like
signal-cli 0.14.11, and found the problems below. The repo's own fake daemon
hides many of them, because it answers differently from the real one.

**Parts A to H are done.** Part I still needs a run with Go 1.18 and the checks
with the real account.

One more problem turned up on the way and is fixed too: the QR code for linking
was drawn with the upper and lower half of every character swapped, so no phone
could have scanned it. Only the link shown as text worked.

## How to work

- Everything in ROADMAP.md section 1 still applies: Go 1.18, standard library
  only, no frontend build step, localhost only, `textContent` for message
  content, and the safety rules for the real account.
- Do the parts in order (A, B, C, …). Steps inside a part go in order too.
- One step = one commit. Tick its box here in the same commit.
- For a server-side step, first write a test that fails, then fix it. For a UI
  step, reproduce the problem in the browser with the fake daemon, fix it, and
  check again.
- Steps marked **(from code)** were found by reading, not seen happening.
  Reproduce them first. If one turns out not to be real, tick it, say so in the
  commit message, and move on.
- Run `make check` before each commit.
- signal-cli facts here were checked against the v0.14.11 source. If the real
  daemon behaves differently, trust the daemon and note it in
  `docs/signal-cli.md`.

---

## Part A: make the fake daemon honest

Do this first. Otherwise the tests keep passing while the real thing fails.

- [x] **A1. Real answer shapes in `cmd/fakedaemon`.**
  - `getUserStatus` returns a **list**:
    `[{"recipient":"+1…","number":"+1…","uuid":"…","isRegistered":true}]`.
    For an unknown number, `uuid` is `null` and `isRegistered` is `false`.
  - `send` with both `timestamp` and `editTimestamp` returns an error:
    "--timestamp cannot be combined with --edit-timestamp". A `timestamp` that
    is not in the past is an error too.
  - `send` returns `{"timestamp": …, "results": [{"type": "SUCCESS"}]}`, using
    the timestamp it was given, or the current time if it was given none.
  - `send` takes attachments apart the way signal-cli does (see B7) and logs
    the file name, type and size it ended up with.
  - `getAvatar` with `contact` returns the error "Could not find avatar"; with
    `profile` it returns a real small PNG. `getAttachment` also returns a real
    PNG, so pictures actually show.
  - Contacts and groups include `messageExpirationTime` (seconds, 0 = off).
  - Event ids look like `<start time>-<number>`, with a new start time on every
    run. An id from an earlier run counts as unknown and replays everything.
  - Add `block`, `unblock`, `updateGroup` (returns `groupId` when creating) and
    `quitGroup`. They are missing today, so those features were never tried.

  *Done when:* the fake daemon's tests cover each of these.

- [x] **A2. Faults on demand.** Add a small endpoint to the fake daemon that
  sets a delay for `send`, and makes a chosen method fail. Several steps below
  need it. Describe it in the README.

- [x] **A3. Correct the test data.** `internal/signal/rpc_test.go` answers
  `getUserStatus` with an object, and `internal/signal/cli_test.go` expects the
  wrong captcha order. Change both to the real behaviour. They should now fail;
  B1 and B4 make them pass, so commit A3 together with those.

---

## Part B: broken with real signal-cli

- [x] **B1. Our own UUID is never found.**
  *Problem:* the code reads the `getUserStatus` answer as one object, but it is
  a list, so every call fails. Consequences: Note to Self is not recognised, our
  messages are stored under the phone number, Edit and Delete never appear, and
  looking up any phone number says "not on Signal". The failed lookup is also
  repeated for every event and request. Each one asks Signal's servers and is
  rate limited.
  *Fix:* read a list and use the entry for the number asked about. Save our own
  UUID with the app data so it is looked up once per account, not per start. The
  `sourceUuid` of any `syncMessage` envelope is also our own UUID. After a
  failure, wait at least a minute before trying again. Once it is known, move
  stored messages whose author is our phone number over to the UUID (author and
  message id).
  In the new-chat panel, tell "the lookup failed" apart from "not on Signal".
  *Done when:* Note to Self has its name and sends with `noteToSelf: true`, and
  the fake daemon's log shows a single `getUserStatus` for our own number.

- [x] **B2. Editing always fails.**
  *Problem:* `handleEdit` sends `timestamp` together with `editTimestamp`.
  *Fix:* send only `editTimestamp` (the latest version's timestamp). Take the
  new version's timestamp from the `send` result and store that one, because the
  next edit has to point at it.
  *Done when:* editing the same message twice in a row works.

- [x] **B3. Linking still needs a restart.**
  *Problem:* `activateAccount` updates the settings, but the signal client keeps
  its old, empty account, so the daemon is never started ("no account
  configured"). Verify has the same problem.
  *Fix:* give the client a way to adopt the new account, and forget any cached
  UUID at the same time. Protect the account field with a lock, since the daemon
  loop reads it from another goroutine. Only one daemon loop may ever run. Once
  linked, the page refreshes itself at once instead of waiting for the next
  status check. If saving the account fails, say so on the page.
  *Done when:* a test with a small script standing in for signal-cli (prints a
  `sgnl://` link, then `Associated with: +12025550101`) shows it being started
  again with `-a +12025550101 … daemon`, without a restart.

- [x] **B4. Captcha registration fails.**
  *Problem:* `--captcha` is placed before `register`, but it is an option *of*
  `register`.
  *Fix:* `signal-cli -a <number> register --captcha <token>`.

- [x] **B5. Text formatting never shows.**
  *Problem:* signal-cli sends style names in capitals (`BOLD`, `ITALIC`,
  `STRIKETHROUGH`, `MONOSPACE`, `SPOILER`); the page looks for lower case.
  *Fix:* compare without regard to case. Also:
  - Overlapping ranges are dropped today, such as bold and italic on the same
    words, or a mention inside bold text **(from code)**. Cut the text at every
    range boundary and apply all styles that cover each piece.
  - Spoilers can never be read **(from code)**. Reveal them on click or Enter.
  - Show names instead of mention placeholders in chat previews, quotes and
    search results too **(from code)**.

  *Done when:* an injected message with bold, bold + italic, a spoiler and a
  mention looks right.

- [x] **B6. Most profile pictures never load.**
  *Problem:* only `getAvatar` with `contact` is tried. Most people have only a
  `profile` picture. Any failure, including "daemon not up yet", is remembered
  as "no picture" until restart. The page also downloads every picture again
  each time the chat list is redrawn, and never frees the old copies.
  *Fix:* try `contact`, then `profile`. Remember "none" only when the daemon
  says "Could not find avatar", and forget that when contacts are reloaded. In
  the page, use a plain `<img>` pointing at `/api/avatar`, falling back to
  initials on error, with a cache header so it is not fetched on every redraw.
  Detect the type with `http.DetectContentType` and serve only PNG, JPEG, GIF
  and WebP.

- [x] **B7. Some file names corrupt the attachment.**
  *Problem:* the file name goes into the data URI unescaped. With
  `Invoice, May.pdf`, signal-cli treats everything after the comma as the file
  contents and sends garbage. A `%` in the name is an error, and a `+` becomes
  a space.
  *Fix:* escape the name with `url.QueryEscape`; signal-cli decodes it.
  *Done when:* a test covers names with `,` `;` `=` `%` `+`, spaces and
  non-English letters, and the fake daemon reports the right name and size.

---

## Part C: wrong message sent, or something lost

- [x] **C1. A reply can quote one person's message to another.**
  *Problem:* start a reply in Alice's chat, switch to Bob, send: Bob receives
  the text Alice wrote. Files waiting to be sent move along in the same way.
  *Fix:* keep the reply, pending files and text per chat. Switching chats shows
  what belongs to the chat now open. Remember the target chat when sending
  starts, and never read "the selected chat" again after an `await`.
  *Done when:* switching back and forth with a pending reply and a pending file
  never shows or sends them in the other chat.

- [x] **C2. Delete has no way out.**
  *Problem:* "Delete for everyone? (Cancel deletes only for you)" deletes the
  message whichever button is pressed. After 24 hours there is no question.
  *Fix:* a small `<dialog>` with "Delete for everyone" (only own messages
  younger than 24 hours), "Delete for me" and "Cancel". Escape means Cancel.
  *Done when:* Cancel and Escape change nothing, for new and old messages.

- [x] **C3. Pressing Enter twice sends twice.**
  *Problem:* the text stays in the box until signal-cli answers. Anything typed
  meanwhile is wiped, and "sending" is never shown.
  *Fix:* when Enter is pressed, take the text, files and reply out of the
  composer at once and cancel the pending draft save. Send messages one after
  another, in order. The server announces the change as soon as the message is
  stored as "sending", so the bubble appears immediately. If the send fails, the
  bubble shows "failed" with Retry; do not put the text back in the box. If the
  request never reached the server, or an upload failed, then do put it back.
  *Done when:* with a 1 second delay in the fake daemon, two quick Enters send
  one message, and text typed while waiting is kept.

- [x] **C4. Closing the tab marks a sent message "failed".**
  *Problem:* the call to signal-cli is tied to the browser's request.
  *Fix:* use the server's own context, with a time limit, for `send`, edit,
  reaction, delete and group calls. (`context.WithoutCancel` is not in 1.18;
  keep a context from `Run`, falling back to `context.Background()` in tests.)
  *Done when:* a test cancels the request during a send and the message still
  ends up "sent".

- [x] **C5. Retry loses attachments and can duplicate.**
  *Problem:* retry copies only the text. A failed photo loses the photo and can
  never be sent. It also uses a new timestamp, so if the first try did get
  through, the other person sees the message twice.
  *Fix:* keep the same stored message and the **same timestamp**, set it back to
  "sending", and send everything again: text, attachments and quote. Other
  Signal apps should treat a repeat with the same timestamp as the same message.
  Ignore a second retry while one is running.
  *Done when:* a failed message with a file and a quote is retried completely.

- [x] **C6. Failures look like success.**
  *Problem:* `api()` in `js/api.js` does not report HTTP errors, and most
  callers ignore errors anyway. A failed block shows "Unblock", as if the person
  were blocked. Group actions, edits, reactions and deletes fail silently.
  *Fix:* throw on any non-2xx answer, in one place. Show a short message on
  screen for anything the user started. Change a label only after success.
  *Done when:* with each call made to fail in turn, the page says so and its
  buttons still tell the truth.

- [x] **C7. Fast chat switching can mix up chats (from code).**
  *Problem:* if a slow answer for chat A arrives after switching to B, A's
  messages are shown under B's name. Loading older messages has the same hole.
  *Fix:* after every `await` in `selectChat`, `loadMessages`, `loadOlder` and
  `loadDraft`, stop if the open chat is no longer the one asked for.

- [x] **C8. Two messages can get the same timestamp (from code).**
  *Problem:* `nextSendTimestamp` counts backwards when several messages are
  sent within milliseconds. It can repeat a value and reverses their order.
  *Fix:* always return more than the last value. If that is not yet in the
  past, wait a few milliseconds.
  *Done when:* a test asks for 1000 timestamps quickly and gets strictly rising
  values, each in the past when returned.

---

## Part D: stored data

- [x] **D1. Changes overwrite each other.**
  *Problem:* handlers read a message, wait for signal-cli, then write the whole
  old copy back. A "delivered" receipt that arrives during the send is
  overwritten with "sent", and a reaction could vanish the same way.
  *Fix:* add one store function that changes a single message under the lock
  (give it the id and a function), and one like it for chat state. Use them
  everywhere instead of get-then-`Update`. Status rules live in one place:
  sending can become failed or sent; then only forward to delivered and read. A
  receipt for a "failed" message makes it delivered, because it did arrive.
  *Done when:* a test with a receipt arriving mid-send ends as "delivered".

- [x] **D2. Reading a group on the phone clears the wrong chat.**
  *Problem:* `readMessages` names the author of each message, and the code uses
  that as the chat id. The group stays unread and that person's private chat is
  marked read.
  *Fix:* find the message by author and timestamp, and mark *its* chat read.
  Ignore unknown messages.

- [x] **D3. Disappearing messages.**
  *Problem:* the countdown starts from the time the message was *sent*. A
  message with a 1 hour timer that was sent 2 hours ago disappears within a
  minute of being read. Reading later messages also moves the countdown of
  earlier ones. Our own messages sent from here never expire.
  *Fix:*
  - Store on each message when its countdown started: for ours, the send time;
    for others, the moment they were read, here or on the phone. Never change it
    afterwards. Messages already stored and read without a start time start
    counting now.
  - signal-cli applies the chat's timer by itself when sending. Take the same
    value from `messageExpirationTime` in `listContacts` / `listGroups` and
    store it on our copy. Reload those lists when a timer change arrives.
  - Add a line in the chat when the setting changes, for example "Disappearing
    messages set to 1 hour" (this was part of roadmap step 4.9). It does not
    count as unread and does not notify.

  *Done when:* tests cover an old message read late, two messages read at
  different times, and an own message.

- [x] **D4. Deleted messages keep their content on disk.**
  *Problem:* a message deleted for everyone is only marked as deleted. Its text
  stays in `messages.json` and is still sent to the page.
  *Fix:* clear the text, quote, attachments, reactions, mentions and styles, and
  remove our local copies of its files. Use the same file clean-up for "delete
  for me" and expired messages.

- [x] **D5. One call shows as four messages.**
  *Problem:* a call arrives as several events (offer, connection updates,
  hang-up), and each becomes a "Call" bubble.
  *Fix:* store one only for `offerMessage`: "Video call" when its `type` is
  `VIDEO_CALL`, otherwise "Voice call". Show one "Group call" line per
  `groupCallUpdate.eraId`.

- [x] **D6. Edits keep old formatting and are not labelled.**
  *Problem:* after an edit, the old bold ranges and mentions stay and land on
  the wrong words. "edited" is shown only on our own messages.
  *Fix:* replace text, styles and mentions together, in received edits and in
  our own. Show "edited" on everyone's messages. Ignore an edit older than the
  version we already have.

- [x] **D7. Names and groups go stale.**
  *Problem:* a group change does not reload groups. Names loaded later do not
  reach an open page. If loading groups fails, all group names are lost.
  *Fix:*
  - Reload on a group `UPDATE`, in received and phone-sent messages.
  - Load when the daemon comes up, not only when someone asks.
  - Keep the old list if loading fails.
  - Run one reload at a time. For a sender who stays unknown, do not reload on
    every message.
  - If names really changed, tell the page, and have it drop its own cached
    names. Do not announce when nothing changed: the page would ask again and
    loop.

- [x] **D8. Protect the data file (from code).**
  - If `messages.json` exists but cannot be read, stop with a clear error.
    Today the app starts empty and then overwrites it.
  - Save the last event id with the data and continue from it after a restart.
    Otherwise messages deleted here can come back when the app restarts while
    the daemon keeps running. Save the id only after the event was applied.

---

## Part E: attachments

- [x] **E1. Pictures we send do not show.**
  *Problem:* `/api/attachment` always asks signal-cli, but files sent from here
  have no id there. The page shows only a link, and the link fails.
  *Fix:* serve our local copy when there is one, and only from
  `data_dir/attachments`. Show it inline like a received file. Keep the security
  rule: safe types inline, everything else as a download.

- [x] **E2. Voice notes and video (from code).**
  *Fix:* add `audio/aac`, `audio/mp4`, `audio/x-m4a`, `video/quicktime` and
  `video/3gpp` to the types served inline; phones commonly use these. Serve with
  `http.ServeContent` so that seeking works. Where the browser cannot play a
  file, show a download link. Use `mime.FormatMediaType` for file names with
  non-English letters.

- [x] **E3. Choosing files (from code).**
  *Fix:* allow several files at once. Say so when a file is over 100 MB instead
  of skipping it silently. Show that an upload is running. Two files uploaded in
  the same millisecond must not overwrite each other. On start, remove uploaded
  files older than a day that no message uses.

---

## Part F: page behaviour

- [x] **F1. The setup screen covers the chats.**
  *Problem:* it appears whenever the daemon is down, including the first seconds
  of every start, and offers Link and Register to someone already linked.
  *Fix:* show it only when no account is set. Otherwise show the slim banner:
  "Starting Signal…" while starting, "Disconnected, trying again…" after that.
  Add "Link again" to the settings, for when the phone has removed this device.

- [x] **F2. New messages throw you out of older history.**
  *Problem:* any change reloads only the last 100 messages.
  *Fix:* let `/api/messages` return everything from a given timestamp on, and
  reload from the oldest message already on screen. Keep the first visible
  message in the same place.
  *Done when:* while reading 200 messages back, an incoming message changes
  nothing on screen except the "jump to newest" button.

- [x] **F3. Search jumps into a dead end.**
  *Problem:* after a jump, newer messages are missing and "jump to newest" is
  hidden.
  *Fix:* load from a little before the found message up to the newest (using the
  option from F2), scroll to it and highlight it briefly. Search results also
  show the chat name and the date.

- [x] **F4. False "New message" notifications.**
  *Problem:* one real message gave four notifications: reading on the phone,
  sending from the phone and a reaction each caused one too.
  *Fix:* the server marks an update as a new message only when a message from
  someone else was added and is less than two minutes old. Notify only for
  those, only when the page is not focused (not merely hidden), and never for
  muted chats. Clicking also brings the window to the front. Keep one on/off
  switch, in the settings, and remove the one in the sidebar.

- [x] **F5. Active chats appear under "Archived".**
  *Problem:* the heading goes in before the first archived chat, but the list is
  not sorted that way.
  *Fix:* list active chats first, then a collapsed "Archived" section.

- [x] **F6. Pin, Mute, Archive and Block labels.**
  *Problem:* the label does not change after a click, and the Block label stays
  from the previous chat.
  *Fix:* one function sets all four from the chat's real state, after every
  change and every chat switch.

- [x] **F7. The theme is lost on reload.**
  *Fix:* apply the saved theme at start, not when the settings are opened.

- [x] **F8. New chats and groups.**
  *Problem:* a chat without messages shows a UUID as its title. Groups without
  messages cannot be opened at all. Creating a group asks for typed UUIDs that
  are shown nowhere. There is no way to add members.
  *Fix:* take the title from `/api/chat-details` when the chat is not in the
  list. Include groups in the new-chat list, and close the panel after choosing.
  For creating a group and adding members, use a dialog with a name field and
  contacts to tick. After leaving a group, hide its composer and say why.

- [x] **F9. "Delete for me" works only on own messages.**
  *Fix:* allow it on any message, here and in `/api/delete`. Identify the
  message by its id, not only by timestamp. Delete for everyone stays limited to
  our own.

- [x] **F10. Reactions and typing (from code).**
  - Reaction counts become buttons: clicking adds that emoji, clicking your own
    removes it. Mark your own, and show who reacted on hover.
  - Close the emoji picker after choosing, on Escape and on a click elsewhere.
  - "Stopped typing" in one chat hides the indicator of another. Check the chat
    and the person. Ignore typing events more than 15 seconds old. Use animated
    dots, as the roadmap asked.

- [x] **F11. Times (from code).**
  *Problem:* a message from two hours ago shows only the weekday, and a brand
  new one shows "0m".
  *Fix:* "now", then minutes up to an hour, then the clock time for today, the
  weekday for the last week, and the date after that. Day separators say "Today"
  and "Yesterday", and include the year when it is not this year.

- [x] **F12. Narrow screens (from code).**
  *Problem:* after "back", the hidden chat still counts as open, so new messages
  in it are marked read.
  *Fix:* going back closes the chat.

- [x] **F13. Keyboard (from code).**
  *Fix:* everything that acts as a button reacts to Enter and Space. Real
  `<button>` elements do this by themselves. This concerns the chat title,
  contact list, search results and chat rows. Keep keyboard focus when the chat
  list is redrawn.

---

## Part G: look and feel

The structure is right, but it does not feel like Signal yet: the sidebar is
mostly stacked buttons. Pure layout work, no tests needed.

- [x] **G1. Sidebar top.** One row with the title, a "new chat" icon button and a
  menu (New group, Settings). Under it a single search box that filters chats
  and also lists matching messages. Remove the Refresh button. Hide the account
  and daemon line while all is well; show it in the settings.
- [x] **G2. Chat rows.** No border around each row, only a hover and a selected
  background. Name and time on the first line, one-line preview and unread badge
  on the second. Small icons for muted and pinned.
- [x] **G3. Chat header.** Avatar, name and a "⋮" menu with Pin, Mute, Archive,
  Block and Details. Before a chat is chosen, show an empty welcome area without
  header buttons or composer. Details open as a panel on the right.
- [x] **G4. Bubbles.** Put React, Reply, Edit and Delete into a small toolbar
  *beside* the bubble on hover and focus, so that they never cover text. Less
  space between messages from the same person. Ticks for sending, sent,
  delivered and read, each with a text label for screen readers.
- [x] **G5. Composer.** A paperclip button instead of the raw file field, a round
  send button, and the text box filling the row without a scroll bar until it is
  tall. Editing happens in the composer with an "Editing message" bar, not in a
  browser prompt.
- [x] **G6. Setup.** Show linking first, with the QR code large and centred. Put
  Register and Verify under "I have a new number".

*Done when:* side by side with Signal Desktop, in light and dark and on a narrow
window, the structure is recognisably the same.

---

## Part H: housekeeping

- [x] **H1.** Run `gofmt -w` on all Go files as one separate commit, and make
  `make check` fail when a file is not formatted.
- [x] **H2.** Run `go test -race ./...` and fix what it reports. Look at the
  fields shared between goroutines without a lock: the account in the config and
  in the client, and the running daemon and link commands. Also, in
  `streamEvents`, the goroutine that reads lines can hang forever when the
  stream is given up; let it end.
- [x] **H3.** Remove leftovers: the "(SendChat replaced by …)" comment,
  `filepathJoin` (use `filepath.Join`), the name check in `handleUpload` that
  can never be true, and the empty `if` around `timer.Reset`.
- [x] **H4.** Bring the docs up to date. `docs/security.md` still says 4096
  characters and phone-number recipients. The README still mentions a poll
  interval. `docs/signal-cli.md` still describes `send` with `recipient` only.
  Describe what changed in parts A to F.

---

## Part I: final check

With the fake daemon:

- [ ] `make check` passes with Go 1.18. (So far: it passes with Go 1.26, and a
      scan found nothing in the standard library newer than 1.18 in use.)
- [x] Parts B and C are checked once more in the browser, in both themes.
- [x] Stopping and starting the fake daemon shows the banner, recovers by
      itself, and loses and duplicates nothing.

With the real account, only after everything above, and with the user present.
Send only to **Note to Self**, or to a contact the user names:

- [ ] A fresh link goes from QR code to chat list without a restart.
- [ ] Note to Self has its name. Text, a photo and a file with a comma in its
      name arrive on the phone intact.
- [ ] Edit twice, react, reply and delete each show correctly on the phone.
- [ ] Bold text and a voice note sent from the phone show and play here.
- [ ] Reading a group on the phone clears that group here, and nothing else.
- [ ] Profile pictures appear.
- [ ] Nothing is left running after exit.
- [ ] Then go through the checklist in ROADMAP.md section 10.
