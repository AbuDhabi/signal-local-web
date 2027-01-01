import { state, personName, isSelf, conversation } from "./state.js";
import { api, attempt, merged, chatQuery } from "./api.js";
import { el, h, icon, iconButton, reconcile, toast, popup, dialog, avatar, avatarKey, colour } from "./dom.js";
import { pieces, plainText, clock, fullTime, dayName } from "./text.js";
import { startReply, startEdit } from "./composer.js";

const PAGE = 100;
const DAY = 24 * 60 * 60 * 1000;

let messages = []; // of the open chat, oldest first
let allLoaded = false; // there is nothing older
let firstUnread = null; // id of the message below the "unread" line
let unreadCount = 0;

const scroller = () => el("messages-scroll");
const nodeOf = (id) => el("messages-list").querySelector('[data-id="' + CSS.escape(id) + '"]');
const mentionName = (m) => {
  const name = personName(m.uuid || m.number || "");
  return name === "Unknown" && m.name ? m.name : name;
};
export const textOf = (m) => plainText(m, mentionName);

// summary describes a message in one line, for a quote or reply bar.
export function summary(m) {
  if (m.text) return textOf(m);
  const a = (m.attachments || [])[0];
  if (!a) return "Message";
  const kind = (a.contentType || "").split("/")[0];
  return { image: "Photo", video: "Video", audio: "Audio" }[kind] || a.filename || "File";
}

// --- loading ---

const fetchMessages = (chatID, query) => api("/api/messages?" + chatQuery(chatID) + query);

// openMessages shows a chat from the start: at the first unread message,
// at the message `target` ({id, timestamp}), or at the end.
export async function openMessages(chatID, target) {
  const unread = (conversation(chatID) || {}).unread || 0;
  messages = [];
  allLoaded = false;
  firstUnread = null;
  pinned = true;
  render();
  let loaded;
  try {
    if (target) {
      // Everything from the target on, and a bit of what came before.
      // ponytail: all at once, also for a message from years ago.
      const parts = await Promise.all([
        fetchMessages(chatID, "&limit=30&before=" + target.timestamp),
        fetchMessages(chatID, "&from=" + target.timestamp),
      ]);
      loaded = parts.flat();
    } else {
      loaded = await fetchMessages(chatID, "&limit=" + Math.min(500, Math.max(PAGE, unread + 20)));
    }
  } catch (e) {
    if (state.chat === chatID) toast("Could not load the messages: " + e.message);
    return;
  }
  if (state.chat !== chatID) return; // another chat was opened meanwhile
  messages = loaded;
  if (unread) {
    const waiting = loaded.filter((m) => m.direction === "incoming" && m.kind !== "info" && !m.deleted).slice(-unread);
    if (waiting.length) firstUnread = waiting[0].id;
    unreadCount = unread;
  }
  render();
  const line = el("messages-list").querySelector(".unread-line");
  if (target) highlight(target);
  else if (line) line.scrollIntoView({ block: "center" });
  onScroll();
}

// refreshMessages loads what is on screen again, and what is new.
export const refreshMessages = merged(async () => {
  const chatID = state.chat;
  if (!chatID) return;
  const from = messages.length ? messages[0].timestamp : 0;
  let loaded;
  try {
    loaded = await fetchMessages(chatID, from ? "&from=" + from : "&limit=" + PAGE);
  } catch (e) {
    return; // the next event or connection tries again
  }
  if (state.chat !== chatID) return;
  // loadOlder may have added some on top in the meantime.
  messages = messages.filter((m) => m.timestamp < from).concat(loaded);
  render();
});

let loadingOlder = false;

async function loadOlder() {
  const chatID = state.chat;
  if (!chatID || loadingOlder || allLoaded || !messages.length) return;
  loadingOlder = true;
  try {
    const older = await fetchMessages(chatID, "&limit=" + PAGE + "&before=" + messages[0].timestamp);
    if (state.chat !== chatID) return;
    allLoaded = !older.length;
    messages = older.concat(messages);
    render();
  } catch (e) {
    /* scrolling again tries again */
  } finally {
    loadingOlder = false;
  }
}

// --- scrolling ---

export const atEnd = () => scroller().scrollHeight - scroller().scrollTop - scroller().clientHeight < 40;
let pinned = true; // stay at the end when something is added

export function scrollToEnd() {
  pinned = true;
  scroller().scrollTop = scroller().scrollHeight;
}

let whenAtEnd = () => {};

function onScroll() {
  pinned = atEnd();
  el("jump-newest").hidden = pinned;
  if (pinned) whenAtEnd();
  if (scroller().scrollTop < 300) loadOlder();
}

function highlight({ id, timestamp }) {
  const message = messages.find((m) => m.id === id || m.timestamp === timestamp || (m.edit_timestamps || []).includes(timestamp));
  const node = message && nodeOf(message.id);
  if (!node) return false;
  pinned = false;
  node.scrollIntoView({ block: "center" });
  node.classList.remove("found");
  void node.offsetWidth; // restarts the animation
  node.classList.add("found");
  return true;
}

// showMessage scrolls to a message of the open chat, loading more of the
// chat when needed.
export async function showMessage(target) {
  if (highlight(target)) return;
  const chatID = state.chat;
  await openMessages(chatID, target);
  if (state.chat === chatID && !highlight(target)) {
    toast("That message is not here any more.");
    scrollToEnd();
  }
}

// bindMessages sets up scrolling; callback runs whenever the end of the
// chat is on screen.
export function bindMessages(callback) {
  whenAtEnd = callback;
  scroller().addEventListener("scroll", onScroll);
  el("jump-newest").addEventListener("click", scrollToEnd);
  // Pictures that finish loading, and the window changing its size.
  const watch = new ResizeObserver(() => {
    if (pinned) scrollToEnd();
  });
  watch.observe(el("messages-list"));
  watch.observe(scroller());
}

// --- drawing ---

// render draws the messages and keeps the first visible one in place.
export function render() {
  const list = el("messages-list");
  const top = scroller().getBoundingClientRect().top;
  const stay = pinned ? null : [...list.querySelectorAll(".msg")].find((n) => n.getBoundingClientRect().bottom > top);
  const before = stay && stay.getBoundingClientRect().top;
  reconcile(list, listItems());
  if (pinned) scrollToEnd();
  else if (stay && stay.isConnected) scroller().scrollTop += stay.getBoundingClientRect().top - before;
  renderTyping();
}

function listItems() {
  const items = [];
  const isGroup = Boolean(state.chat) && state.chat.startsWith("group:");
  messages.forEach((m, i) => {
    const day = dayName(m.timestamp);
    const before = messages[i - 1];
    const after = messages[i + 1];
    if (!before || dayName(before.timestamp) !== day) {
      const key = "day " + new Date(m.timestamp).toDateString();
      items.push({ key, sig: day, make: () => h("div", { class: "day" }, h("span", null, day)) });
    }
    if (m.id === firstUnread) {
      const text = unreadCount + (unreadCount === 1 ? " unread message" : " unread messages");
      items.push({ key: "unread", sig: text, make: () => h("div", { class: "unread-line" }, h("span", null, text)) });
    }
    if (m.kind) {
      const text = m.text;
      items.push({ key: m.id, sig: "line " + text, make: () => lineFor(m) });
      return;
    }
    // Messages of one person within a few minutes belong together.
    const together = (a, b) => a && b && !a.kind && !b.kind && a.author === b.author
      && Math.abs(a.timestamp - b.timestamp) < 5 * 60 * 1000 && dayName(a.timestamp) === dayName(b.timestamp);
    const first = !together(before, m) || m.id === firstUnread;
    const last = !together(m, after) || (after && after.id === firstUnread);
    items.push({
      key: m.id,
      sig: "message",
      make: () => h("div", { class: "msg", "data-id": m.id }),
      update: (node) => updateMessage(node, m, { first, last, isGroup }),
    });
  });
  return items;
}

// lineFor draws what is not a message but happened in the chat.
function lineFor(m) {
  return h("div", { class: "msg line", "data-id": m.id },
    h("span", null, icon(m.kind === "call" ? "call" : "timer"), m.text, h("time", { title: fullTime(m.timestamp) }, clock(m.timestamp))),
    h("div", { class: "tools" }, iconButton("trash", "Delete", () => deleteMessage(m))));
}

function updateMessage(node, m, { first, last, isGroup }) {
  const out = m.direction === "outgoing";
  const found = node.classList.contains("found") ? " found" : "";
  node.className = "msg" + (out ? " out" : " in") + (first ? " first" : "") + (last ? " last" : "") + found;
  const name = personName(m.author);
  const parts = [];
  if (isGroup && !out) {
    parts.push({
      key: "avatar",
      sig: last ? avatarKey(m.author, name) : "",
      make: () => (last ? avatar(m.author, name) : h("span", { class: "avatar-space" })),
    });
  }
  parts.push({ key: "stack", sig: "", make: () => h("div", { class: "stack" }), update: (stack) => updateStack(stack, m, isGroup && !out && first) });
  const canChange = out && !m.deleted && !["sending", "failed"].includes(m.status) && Date.now() - m.timestamp < DAY;
  parts.push({ key: "tools", sig: [m.deleted, m.status === "failed" || m.status === "sending", canChange, Boolean(m.text)].join(), make: () => toolsFor(m, canChange) });
  reconcile(node, parts);
  node.message = m; // what the buttons act on
}

// updateStack draws the bubble and the reactions under it.
function updateStack(stack, m, withAuthor) {
  const reactions = m.deleted ? [] : m.reactions || [];
  const items = [{
    key: "bubble",
    sig: "",
    make: () => h("div", { class: "bubble" }),
    update: (bubble) => {
      bubble.className = "bubble" + (m.deleted ? " deleted" : "");
      reconcile(bubble, bubbleParts(m, withAuthor));
    },
  }];
  if (reactions.length) {
    items.push({ key: "reactions", sig: JSON.stringify(reactions.map((r) => [r.emoji, personName(r.author)])), make: () => reactionsFor(m, reactions) });
  }
  reconcile(stack, items);
}

function bubbleParts(m, withAuthor) {
  const parts = [];
  if (withAuthor) {
    const name = personName(m.author);
    parts.push({ key: "author", sig: name, make: () => {
      const node = h("div", { class: "author" }, name);
      node.style.color = colour(m.author);
      return node;
    } });
  }
  if (m.deleted) {
    parts.push({ key: "text", sig: "deleted", make: () => h("div", { class: "text" }, m.direction === "outgoing" ? "You deleted this message" : "This message was deleted") });
  } else {
    if (m.quote) {
      const author = m.quote.authorUuid || m.quote.authorNumber || m.quote.author || "";
      const name = personName(author);
      const text = summary(m.quote);
      parts.push({ key: "quote", sig: name + "|" + text, make: () => h("button", {
        class: "quote",
        title: "Show the original message",
        onclick: () => showMessage({ id: author + ":" + m.quote.id, timestamp: m.quote.id }),
      }, h("span", { class: "quote-author" }, name), h("span", { class: "quote-text" }, text)) });
    }
    (m.attachments || []).forEach((a, i) => {
      parts.push({ key: "attachment" + i, sig: JSON.stringify([a.id, a.contentType, a.filename]), make: () => attachmentFor(m, a, i) });
    });
    if (m.text) {
      const names = (m.mentions || []).map(mentionName);
      parts.push({ key: "text", sig: JSON.stringify([m.text, m.text_styles, m.mentions, names]), make: () => h("div", { class: "text", dir: "auto" }, textNodes(m)) });
    }
  }
  const edited = !m.deleted && (m.edit_timestamps || []).length > 0;
  parts.push({ key: "meta", sig: [edited, m.expires_in_seconds > 0, m.status, clock(m.timestamp)].join(), make: () => h("div", { class: "meta" },
    edited && h("span", null, "edited"),
    m.expires_in_seconds > 0 && icon("timer", "Disappearing message"),
    h("time", { title: fullTime(m.timestamp) }, clock(m.timestamp)),
    m.direction === "outgoing" && !m.deleted && statusFor(m)) });
  if (m.status === "failed" && !m.deleted) {
    parts.push({ key: "retry", sig: "", make: () => h("button", {
      class: "btn retry",
      onclick: (e) => {
        e.target.disabled = true;
        attempt("Not sent", "/api/retry", { message_id: m.id }).finally(() => { e.target.disabled = false; });
      },
    }, "Retry") });
  }
  return parts;
}

function statusFor(m) {
  switch (m.status) {
    case "sending": return icon("sending", "Sending");
    case "sent": return icon("sent", "Sent");
    case "delivered": return icon("delivered", "Delivered");
    case "read": {
      const ticks = icon("delivered", "Read");
      ticks.classList.add("read");
      return ticks;
    }
    case "failed": return h("span", { class: "failed" }, icon("failed"), "Not sent");
  }
  return null;
}

// --- content ---

const STYLES = { BOLD: "strong", ITALIC: "em", STRIKETHROUGH: "s", MONOSPACE: "code" };

function textNodes(m) {
  const out = [];
  let hidden = null; // the spoiler being filled
  for (const piece of pieces(m.text, m.text_styles, m.mentions, mentionName)) {
    let node = document.createTextNode(piece.text);
    for (const [style, tag] of Object.entries(STYLES)) {
      if (piece.styles.has(style)) node = h(tag, null, node);
    }
    if (piece.styles.has("MENTION")) node = h("span", { class: "mention" }, node);
    if (piece.link) node = h("a", { href: piece.link, target: "_blank", rel: "noopener noreferrer" }, node);
    if (piece.spoiler === undefined) {
      hidden = null;
      out.push(node);
      continue;
    }
    if (!hidden || hidden.number !== piece.spoiler) {
      hidden = { number: piece.spoiler, node: spoiler() };
      out.push(hidden.node);
    }
    hidden.node.append(node);
  }
  return out;
}

function spoiler() {
  const node = h("span", { class: "spoiler", role: "button", tabindex: "0", "aria-label": "Spoiler, press to show" });
  const reveal = (e) => {
    if (!node.hasAttribute("role") || (e.type === "keydown" && e.key !== "Enter" && e.key !== " ")) return;
    e.preventDefault(); // also keeps a link inside from opening yet
    node.classList.add("shown");
    for (const name of ["role", "tabindex", "aria-label"]) node.removeAttribute(name);
  };
  node.addEventListener("click", reveal);
  node.addEventListener("keydown", reveal);
  return node;
}

const PICTURES = ["image/png", "image/jpeg", "image/gif", "image/webp"];

function attachmentFor(m, a, index) {
  const url = "/api/attachment?message_id=" + encodeURIComponent(m.id) + "&index=" + index;
  const type = (a.contentType || "").toLowerCase().split(";")[0];
  const name = a.filename || (a.isVoiceNote ? "Voice message" : "Attachment");
  const download = () => h("a", { class: "file", href: url, download: a.filename || "attachment" }, icon("file"),
    h("span", null, name, a.size > 0 && h("small", null, sizeText(a.size))));
  const box = h("div", { class: "attachment" });
  // What the browser cannot show becomes a download.
  const show = (node, media) => {
    media.addEventListener("error", () => box.replaceChildren(download()));
    box.append(node);
    return box;
  };
  if (PICTURES.includes(type)) {
    const img = h("img", { loading: "lazy", src: url, alt: a.caption || name });
    if (a.width > 0 && a.height > 0) {
      // Takes its place before it is loaded.
      const scale = Math.min(1, 320 / a.width, 320 / a.height);
      img.width = Math.round(a.width * scale);
      img.height = Math.round(a.height * scale);
    }
    return show(h("a", { href: url, target: "_blank", rel: "noopener" }, img), img);
  }
  if (type.startsWith("audio/") || type.startsWith("video/")) {
    const player = h(type.split("/")[0], { controls: true, preload: "metadata", src: url, "aria-label": name });
    return show(player, player);
  }
  box.append(download());
  return box;
}

function sizeText(bytes) {
  if (bytes < 1024) return bytes + " B";
  if (bytes < 1024 * 1024) return Math.round(bytes / 1024) + " KB";
  return (bytes / 1024 / 1024).toFixed(1) + " MB";
}

// --- actions ---

function toolsFor(m, canChange) {
  const current = (e) => e.target.closest(".msg").message;
  const sent = !["sending", "failed"].includes(m.status);
  return h("div", { class: "tools" },
    !m.deleted && sent && iconButton("react", "React", (e) => pickReaction(e.currentTarget, current(e))),
    !m.deleted && sent && iconButton("reply", "Reply", (e) => startReply(current(e))),
    canChange && m.text && iconButton("edit", "Edit", (e) => startEdit(current(e))),
    m.status !== "sending" && iconButton("trash", "Delete", (e) => deleteMessage(current(e))));
}

async function deleteMessage(m) {
  const everyone = m.direction === "outgoing" && !m.kind && !m.deleted && !["sending", "failed"].includes(m.status) && Date.now() - m.timestamp < DAY;
  const scope = await dialog("Delete message?", h("p", null, everyone
    ? "“Delete for me” removes it only here, not on your phone."
    : "It is removed only here, not on your phone or for others."), [
    everyone && ["Delete for everyone", "everyone", "danger"],
    ["Delete for me", "me", "danger"],
  ].filter(Boolean));
  if (scope) await attempt("Could not delete the message", "/api/delete", { message_id: m.id, scope });
}

const react = (m, emoji) => attempt("Could not send the reaction", "/api/react", { message_id: m.id, emoji });
const ownReaction = (m) => ((m.reactions || []).find((r) => isSelf(r.author)) || {}).emoji;

function reactionsFor(m, reactions) {
  const who = new Map(); // emoji -> names
  for (const r of reactions) who.set(r.emoji, (who.get(r.emoji) || []).concat(personName(r.author)));
  return h("div", { class: "reactions" }, [...who].map(([emoji, names]) => {
    const own = reactions.some((r) => r.emoji === emoji && isSelf(r.author));
    return h("button", {
      class: "reaction",
      title: names.join(", "),
      "aria-pressed": String(own),
      "aria-label": emoji + " from " + names.join(", ") + (own ? ", press to remove yours" : ", press to add"),
      onclick: () => react(m, own ? "" : emoji),
    }, emoji, names.length > 1 && h("span", null, String(names.length)));
  }));
}

// firstEmoji returns the emoji a text starts with, or "".
function firstEmoji(text) {
  const Segmenter = Intl.Segmenter;
  const first = Segmenter ? [...new Segmenter().segment(text.trim())].map((s) => s.segment)[0] || "" : text.trim();
  return /\p{Extended_Pictographic}|\p{Regional_Indicator}|[0-9#*]\uFE0F?\u20E3/u.test(first) ? first : "";
}

function pickReaction(anchor, m) {
  const own = ownReaction(m);
  const choose = (emoji) => {
    box.hidePopover();
    react(m, emoji);
  };
  const input = h("input", { type: "text", placeholder: "Other emoji", "aria-label": "Other emoji", size: "10" });
  const box = popup(anchor, h("form", {
    class: "emoji-picker",
    onsubmit: (e) => {
      e.preventDefault();
      const emoji = firstEmoji(input.value);
      if (emoji) choose(emoji);
      else toast("That is not an emoji.");
    },
  }, ["👍", "❤️", "😂", "😮", "😢", "👎"].map((emoji) => h("button", {
    class: "emoji",
    "aria-pressed": String(emoji === own),
    "aria-label": (emoji === own ? "Remove " : "React with ") + emoji,
    onclick: () => choose(emoji === own ? "" : emoji),
  }, emoji)), input), "React");
}

// --- typing ---

const typing = new Map(); // chat id -> Map(author -> {since, timer})

export function setTyping(chatID, author, active) {
  const authors = typing.get(chatID) || new Map();
  typing.set(chatID, authors);
  if (authors.has(author)) clearTimeout(authors.get(author).timer);
  authors.delete(author);
  if (active) {
    authors.set(author, { since: Date.now(), timer: setTimeout(() => setTyping(chatID, author, false), 15000) });
  }
  if (chatID === state.chat) renderTyping();
}

function renderTyping() {
  const authors = typing.get(state.chat) || new Map();
  // Whoever has just written is not typing any more.
  const last = messages[messages.length - 1];
  const names = [...authors].filter(([author, t]) => !last || last.author !== author || last.timestamp < t.since)
    .map(([author]) => personName(author));
  const box = el("typing");
  const shown = !box.hidden;
  box.hidden = !names.length;
  if (pinned && shown === box.hidden) scrollToEnd();
  const text = names.length > 1 ? names.join(", ") + " are typing" : names[0] + " is typing";
  if (names.length && box.dataset.text !== text) {
    box.dataset.text = text;
    box.replaceChildren(text, h("span", { class: "dots", "aria-hidden": "true" }, h("i"), h("i"), h("i")));
  }
}
