import { state } from "./state.js";
import { api, el, postJSON } from "./api.js";
import { makeAvatar } from "./chatlist.js";
import { loadConversations } from "./chatlist.js";
import { setReplyQuote } from "./composer.js";

const URL_RE = /(https?:\/\/[^\s]+)/g;

function appendTextWithLinks(parent, text) {
  let last = 0;
  URL_RE.lastIndex = 0;
  for (const match of text.matchAll(URL_RE)) {
    if (match.index > last) parent.appendChild(document.createTextNode(text.slice(last, match.index)));
    const a = document.createElement("a");
    a.href = match[0];
    a.textContent = match[0];
    a.target = "_blank";
    a.rel = "noopener noreferrer";
    parent.appendChild(a);
    last = match.index + match[0].length;
  }
  if (last < text.length) parent.appendChild(document.createTextNode(text.slice(last)));
}

// Render text with styles/mentions as DOM nodes (roadmap 4.10):
// ranges are UTF-16 offsets (JavaScript string indexes), sorted
// and non-overlapping. Links are detected inside plain segments.
function appendFormattedText(parent, text, m) {
  const ranges = [];
  for (const s of (m.text_styles || [])) {
    if (s.length > 0) ranges.push({ start: s.start, length: s.length, style: s.style });
  }
  for (const mn of (m.mentions || [])) {
    if (mn.length > 0) ranges.push({ start: mn.start, length: mn.length, mention: mn });
  }
  ranges.sort((a, b) => a.start - b.start);
  let pos = 0;
  let lastEnd = 0;
  for (const r of ranges) {
    if (r.start < lastEnd || r.start > text.length) continue;
    if (r.start > pos) appendTextWithLinks(parent, text.slice(pos, r.start));
    const segment = text.slice(r.start, Math.min(r.start + r.length, text.length));
    if (r.mention) {
      const span = document.createElement("span");
      span.className = "mention";
      span.textContent = "@" + (state.contactNames.get(r.mention.uuid || "") || state.contactNames.get(r.mention.number || "") || r.mention.name || r.mention.number || "");
      parent.appendChild(span);
    } else {
      let node;
      switch (r.style) {
        case "bold": node = document.createElement("strong"); break;
        case "italic": node = document.createElement("em"); break;
        case "strikethrough": node = document.createElement("s"); break;
        case "monospace": node = document.createElement("code"); break;
        case "spoiler": node = document.createElement("span"); node.className = "spoiler"; break;
        default: appendTextWithLinks(parent, segment); node = null; break;
      }
      if (node) {
        appendTextWithLinks(node, segment);
        parent.appendChild(node);
      }
    }
    pos = r.start + r.length;
    lastEnd = pos;
  }
  if (pos < text.length) appendTextWithLinks(parent, text.slice(pos));
}

function dayLabel(ts) {
  return new Date(ts).toLocaleDateString(undefined, { weekday: "short", day: "numeric", month: "short" });
}

function timeLabel(ts) {
  return new Date(ts).toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" });
}

async function loadContactNames() {
  if (state.contacts.length) return;
  try {
    state.contacts = await (await api("/api/contacts")).json();
    for (const c of state.contacts) {
      const name = c.nickName || c.name || (c.profile ? (c.profile.givenName + " " + c.profile.familyName).trim() : "") || c.number;
      if (c.uuid) state.contactNames.set(c.uuid, name);
      if (c.number) state.contactNames.set(c.number, name);
    }
  } catch (e) { /* names fall back to UUID */ }
}

function authorName(author) {
  return state.contactNames.get(author) || author;
}

// Typing indicator (roadmap 4.3): shown only for the selected
// chat, cleared on STOPPED, on a new message, or after 15s.
export function showTyping(chatID, author) {
  if (chatID !== state.selectedChat) return;
  state.typingChat = chatID;
  state.typingAuthor = author;
  if (state.typingTimer) clearTimeout(state.typingTimer);
  state.typingTimer = setTimeout(hideTyping, 15000);
  const ind = el("typing-indicator");
  if (ind) {
    ind.hidden = false;
    ind.textContent = (author ? authorName(author) + " is typing" : "Typing") + " …";
  }
}

export function hideTyping() {
  state.typingChat = null;
  state.typingAuthor = "";
  if (state.typingTimer) clearTimeout(state.typingTimer);
  const ind = el("typing-indicator");
  if (ind) ind.hidden = true;
}

function renderMessages() {
  hideTyping();
  const container = el("messages-list");
  if (!container) return;
  container.innerHTML = "";
  let lastDay = "";
  let lastAuthor = "";
  let lastDirection = "";
  for (const m of state.messages) {
    const day = dayLabel(m.timestamp);
    if (day !== lastDay) {
      const sep = document.createElement("div");
      sep.className = "date-sep";
      sep.textContent = day;
      container.appendChild(sep);
      lastDay = day;
      lastAuthor = "";
    }
    const outgoing = m.direction === "outgoing";
    const newGroup = m.author !== lastAuthor || outgoing !== (lastDirection === "outgoing");
    lastAuthor = m.author;
    lastDirection = m.direction;
    if (state.chatType === "group" && !outgoing && newGroup) {
      const header = document.createElement("div");
      header.className = "author-row";
      header.appendChild(makeAvatar(authorName(m.author), m.author));
      const name = document.createElement("span");
      name.className = "author-name";
      name.textContent = authorName(m.author);
      header.appendChild(name);
      container.appendChild(header);
    }
    const bubble = document.createElement("div");
    bubble.className = "bubble" + (outgoing ? " outgoing" : " incoming");
    bubble.dataset.messageId = m.id || "";
    if (m.deleted) {
      bubble.classList.add("deleted");
      bubble.textContent = "This message was deleted";
    } else {
      if (m.quote) {
        const quote = document.createElement("div");
        quote.className = "quote";
        const qAuthor = document.createElement("div");
        qAuthor.className = "quote-author";
        qAuthor.textContent = authorName(m.quote.authorUuid || m.quote.author || "");
        const qText = document.createElement("div");
        qText.textContent = m.quote.text || "";
        quote.append(qAuthor, qText);
        quote.classList.add("quote-clickable");
        quote.addEventListener("click", () => {
          const targetId = (m.quote.authorUuid || m.quote.author || "") + ":" + m.quote.id;
          const node = el("messages-scroll").querySelector('[data-message-id="' + CSS.escape(targetId) + '"]');
          if (node) {
            el("messages-scroll").scrollTop = node.offsetTop - 60;
          }
        });
        bubble.appendChild(quote);
      }
      const body = document.createElement("div");
      body.className = "bubble-body";
      if (m.text) appendFormattedText(body, m.text, m);
      if (m.attachments && m.attachments.length) {
        for (let i = 0; i < m.attachments.length; i++) {
          const att = m.attachments[i];
          const url = "/api/attachment?message_id=" + encodeURIComponent(m.id || "") + "&index=" + i;
          const ct = (att.contentType || "").toLowerCase();
          if (ct.startsWith("image/") && att.id) {
            const img = document.createElement("img");
            img.src = url;
            img.alt = att.filename || "image";
            img.className = "bubble-image";
            if (att.width && att.height) {
              img.style.aspectRatio = att.width + "/" + att.height;
            }
            img.addEventListener("click", () => window.open(url, "_blank"));
            body.appendChild(img);
          } else if (ct.startsWith("audio/") && att.id) {
            const audio = document.createElement("audio");
            audio.controls = true;
            audio.src = url;
            body.appendChild(audio);
          } else if (ct.startsWith("video/") && att.id) {
            const video = document.createElement("video");
            video.controls = true;
            video.src = url;
            if (att.width && att.height) video.style.aspectRatio = att.width + "/" + att.height;
            body.appendChild(video);
          } else {
            const a = document.createElement("a");
            a.href = url;
            a.textContent = att.filename || "[attachment]";
            a.download = att.filename || "";
            body.appendChild(a);
          }
        }
      }
      if (!m.text && !m.attachments?.length && m.view_once) body.textContent = "View-once message";
      bubble.appendChild(body);
      if (m.expires_in_seconds) {
        const timer = document.createElement("span");
        timer.className = "bubble-timer";
        timer.textContent = "⏱";
        timer.setAttribute("aria-label", "Disappearing message");
        bubble.appendChild(timer);
      }
      if (outgoing && m.edit_timestamps && m.edit_timestamps.length) {
        const edited = document.createElement("span");
        edited.className = "bubble-edited";
        edited.textContent = "edited";
        bubble.appendChild(edited);
      }
      if (outgoing && m.status) {
        const status = document.createElement("span");
        status.className = "bubble-status";
        status.textContent = m.status;
        bubble.appendChild(status);
        if (m.status === "failed") {
          const retry = document.createElement("button");
          retry.type = "button";
          retry.className = "retry-btn";
          retry.textContent = "Retry";
          retry.setAttribute("aria-label", "Retry failed message");
          retry.addEventListener("click", async () => {
            try {
              await postJSON("/api/retry", { chat_id: m.chat_id, timestamp: m.timestamp });
              await loadMessages({ preserve: true });
              await loadConversations();
            } catch (err) { /* status stays failed */ }
          });
          bubble.appendChild(retry);
        }
      }
    }
    const time = document.createElement("span");
    time.className = "bubble-time";
    time.textContent = timeLabel(m.timestamp);
    bubble.appendChild(time);
    if (m.reactions && m.reactions.length) {
      const counts = new Map();
      for (const r of m.reactions) counts.set(r.emoji, (counts.get(r.emoji) || 0) + 1);
      const row = document.createElement("div");
      row.className = "reactions-row";
      for (const [emoji, n] of counts) {
        const span = document.createElement("span");
        span.className = "reaction-count";
        span.textContent = emoji + " " + n;
        row.appendChild(span);
      }
      bubble.appendChild(row);
    }
    if (!m.deleted) {
      const reply = document.createElement("button");
      reply.type = "button";
      reply.className = "bubble-action";
      reply.textContent = "Reply";
      reply.setAttribute("aria-label", "Reply to this message");
      reply.addEventListener("click", () => {
        setReplyQuote({ author: m.author, id: m.timestamp, text: m.text });
      });
      bubble.appendChild(reply);
      const react = document.createElement("button");
      react.type = "button";
      react.className = "bubble-action react-btn";
      react.textContent = "React";
      react.setAttribute("aria-label", "React to this message");
      react.addEventListener("click", () => openReactionPicker(bubble, m));
      bubble.appendChild(react);
      if (outgoing && m.author === state.ownUUID) {
        const within24h = Date.now() - m.timestamp <= 24 * 60 * 60 * 1000;
        if (within24h) {
          const editBtn = document.createElement("button");
          editBtn.type = "button";
          editBtn.className = "bubble-action edit-btn";
          editBtn.textContent = "Edit";
          editBtn.setAttribute("aria-label", "Edit this message");
          editBtn.addEventListener("click", async () => {
            const text = window.prompt("Edit message", m.text || "");
            if (text === null || !text.trim()) return;
            try {
              await postJSON("/api/edit", { chat_id: m.chat_id, timestamp: m.timestamp, text: text.trim() });
              await loadMessages({ preserve: true });
              await loadConversations();
            } catch (err) { /* edit failed */ }
          });
          bubble.appendChild(editBtn);
        }
        const deleteBtn = document.createElement("button");
        deleteBtn.type = "button";
        deleteBtn.className = "bubble-action delete-btn";
        deleteBtn.textContent = "Delete";
        deleteBtn.setAttribute("aria-label", "Delete this message");
        deleteBtn.addEventListener("click", async () => {
          const scope = within24h && window.confirm("Delete for everyone? (Cancel deletes only for you)") ? "everyone" : "me";
          try {
            await postJSON("/api/delete", { chat_id: m.chat_id, timestamp: m.timestamp, scope });
            await loadMessages({ preserve: true });
            await loadConversations();
          } catch (err) { /* delete failed */ }
        });
        bubble.appendChild(deleteBtn);
      }
    }
    container.appendChild(bubble);
  }
}

async function sendReaction(m, emoji, remove) {
  try {
    await postJSON("/api/react", { chat_id: m.chat_id, author: m.author, timestamp: m.timestamp, emoji, remove });
    await loadMessages({ preserve: true });
    await loadConversations();
  } catch (err) { /* reaction stays as before */ }
}

function openReactionPicker(bubble, m) {
  const old = bubble.querySelector(".reaction-picker");
  if (old) { old.remove(); return; }
  const picker = document.createElement("div");
  picker.className = "reaction-picker";
  const own = (m.reactions || []).find((r) => r.author === state.ownUUID);
  for (const emoji of ["👍", "❤️", "😂", "😮", "😢", "👎"]) {
    const b = document.createElement("button");
    b.type = "button";
    b.textContent = emoji;
    b.setAttribute("aria-label", "React with " + emoji);
    b.addEventListener("click", () => sendReaction(m, emoji, false));
    picker.appendChild(b);
  }
  if (own) {
    const removeBtn = document.createElement("button");
    removeBtn.type = "button";
    removeBtn.textContent = "Remove my reaction";
    removeBtn.setAttribute("aria-label", "Remove my reaction");
    removeBtn.addEventListener("click", () => sendReaction(m, "", true));
    picker.appendChild(removeBtn);
  }
  const input = document.createElement("input");
  input.type = "text";
  input.placeholder = "Custom emoji…";
  input.setAttribute("aria-label", "Custom emoji");
  const send = document.createElement("button");
  send.type = "button";
  send.textContent = "Send";
  send.setAttribute("aria-label", "Send custom reaction");
  send.addEventListener("click", () => {
    if (input.value.trim()) sendReaction(m, input.value.trim(), false);
  });
  picker.append(input, send);
  bubble.appendChild(picker);
}

function scrollContainer() { return el("messages-scroll"); }

function isAtBottom() {
  const c = scrollContainer();
  if (!c) return true;
  return c.scrollHeight - c.scrollTop - c.clientHeight <= 40;
}

export function scrollToBottom() {
  const c = scrollContainer();
  if (c) { c.scrollTop = c.scrollHeight; state.atBottom = true; }
  const jump = el("jump-newest");
  if (jump) jump.hidden = true;
}

export function scrollToFirstUnread(lastRead) {
  const c = scrollContainer();
  if (!c || !lastRead) return false;
  const first = state.messages.find((m) => m.direction === "incoming" && m.timestamp > lastRead);
  if (!first) return false;
  const node = c.querySelector('[data-message-id="' + CSS.escape(first.id || "") + '"]');
  if (node) {
    c.scrollTop = node.offsetTop - 60;
    state.atBottom = false;
    const jump = el("jump-newest");
    if (jump) jump.hidden = false;
    return true;
  }
  return false;
}

async function fetchChatState(chatID) {
  try { return await (await api("/api/chat-state?chat_id=" + encodeURIComponent(chatID))).json(); }
  catch (e) { return {}; }
}

export async function loadMessages(opts) {
  opts = opts || {};
  if (!state.selectedChat) return;
  const wasAtBottom = isAtBottom();
  await loadContactNames();
  let url = "/api/messages?chat_id=" + encodeURIComponent(state.selectedChat) + "&limit=100";
  if (opts.target) url += "&before=" + (opts.target + 1);
  let msgs = [];
  try { msgs = await (await api(url)).json(); } catch (e) { return; }
  state.messages = msgs;
  renderMessages();
  if (opts.target) {
    const node = el("messages-scroll").querySelector('[data-message-id="' + CSS.escape(state.ownUUID + ":" + opts.target) + '"]')
      || el("messages-scroll").querySelector('[data-message-id$=":' + opts.target + '"]');
    if (node) el("messages-scroll").scrollTop = node.offsetTop - 60;
  }
  if (opts.initial) {
    const cs = await fetchChatState(state.selectedChat);
    if (!scrollToFirstUnread(cs.last_read)) scrollToBottom();
  } else if (opts.preserve && !wasAtBottom) {
    state.atBottom = false;
    const jump = el("jump-newest");
    if (jump) jump.hidden = false;
  } else {
    scrollToBottom();
  }
}

export async function loadOlder() {
  if (!state.selectedChat || state.loadingOlder || !state.messages.length) return;
  state.loadingOlder = true;
  const c = scrollContainer();
  const before = state.messages[0].timestamp;
  const oldHeight = c ? c.scrollHeight : 0;
  const oldTop = c ? c.scrollTop : 0;
  let older = [];
  try {
    older = await (await api("/api/messages?chat_id=" + encodeURIComponent(state.selectedChat) + "&limit=100&before=" + before)).json();
  } catch (e) { state.loadingOlder = false; return; }
  state.loadingOlder = false;
  if (!older.length) return;
  state.messages = older.concat(state.messages);
  renderMessages();
  if (c) c.scrollTop = oldTop + (c.scrollHeight - oldHeight);
}

export function bindMessagesScroll() {
  const c = scrollContainer();
  if (!c) return;
  c.addEventListener("scroll", () => {
    state.atBottom = isAtBottom();
    const jump = el("jump-newest");
    if (jump) jump.hidden = state.atBottom;
    if (c.scrollTop < 200) loadOlder();
  });
  const jump = el("jump-newest");
  if (jump) jump.addEventListener("click", scrollToBottom);
}
