import { state } from "./state.js";
import { api, merged } from "./api.js";
import { el, h, icon, reconcile, avatar, avatarKey } from "./dom.js";
import { listTime } from "./text.js";

let open = () => {}; // opens a chat: (chatID, target)
let query = ""; // what is in the search box
let found = { query: "", messages: [] }; // messages for a query
let showArchived = false;

export const loadConversations = merged(async () => {
  try {
    state.conversations = await api("/api/conversations");
  } catch (e) {
    return; // the next event or connection tries again
  }
  const unread = state.conversations.reduce((sum, c) => sum + (c.muted ? 0 : c.unread || 0), 0);
  document.title = (unread ? "(" + unread + ") " : "") + "Signal — Local Web";
  renderConversations();
});

const heading = (text) => ({ key: "heading " + text, sig: "", make: () => h("li", { class: "heading" }, text) });

export function renderConversations() {
  const q = query.toLowerCase();
  const items = [];
  const row = (c) => items.push({ key: c.chat_id, sig: rowKey(c), make: () => h("li", null, chatRow(c)) });
  if (q) {
    const chats = state.conversations.filter((c) => c.name.toLowerCase().includes(q));
    if (chats.length) items.push(heading("Chats"));
    chats.forEach(row);
    const messages = found.query === query ? found.messages : [];
    if (messages.length) items.push(heading("Messages"));
    for (const m of messages) {
      items.push({ key: "found " + m.message_id, sig: query + "|" + m.chat_name + "|" + m.text + listTime(m.timestamp), make: () => h("li", null, resultRow(m)) });
    }
    if (!chats.length && !messages.length && found.query === query) items.push(heading("Nothing found"));
  } else {
    const archived = state.conversations.filter((c) => c.archived);
    state.conversations.filter((c) => !c.archived).forEach(row);
    if (!state.conversations.length) items.push(heading("No chats yet"));
    if (archived.length) {
      const unread = archived.some((c) => c.unread);
      items.push({
        key: "archived",
        sig: [archived.length, showArchived, unread].join(),
        make: () => h("li", null, h("button", {
          class: "archived-toggle",
          "aria-expanded": String(showArchived),
          onclick: () => {
            showArchived = !showArchived;
            renderConversations();
          },
        }, icon("down"), "Archived (" + archived.length + ")", unread && h("span", { class: "dot", role: "img", "aria-label": "unread messages" }))),
      });
      if (showArchived) archived.forEach(row);
    }
  }
  reconcile(el("conversations"), items);
}

const rowKey = (c) => JSON.stringify([
  avatarKey(c.chat_id, c.name), c.last_text, listTime(c.last_at), c.unread, c.muted, c.pinned, c.blocked, c.chat_id === state.chat,
]);

function chatRow(c) {
  return h("button", { class: "chat-row", "data-chat": c.chat_id, "aria-current": c.chat_id === state.chat ? "true" : undefined, onclick: () => open(c.chat_id) },
    avatar(c.chat_id, c.name),
    h("span", { class: "row-body" },
      h("span", { class: "row-line" },
        h("span", { class: "row-name" }, c.name),
        c.muted && icon("muted", "Muted"),
        c.pinned && icon("pinned", "Pinned"),
        h("time", null, listTime(c.last_at))),
      h("span", { class: "row-line" },
        h("span", { class: "row-preview" }, c.blocked ? "Blocked" : c.last_text),
        c.unread > 0 && h("span", { class: "badge", "aria-label": c.unread + " unread" }, String(c.unread)))));
}

function resultRow(m) {
  // Start shortly before the match, so that it is in view.
  const at = m.text.toLowerCase().indexOf(query.toLowerCase());
  const text = at > 30 ? "…" + m.text.slice(at - 20) : m.text;
  const from = text.toLowerCase().indexOf(query.toLowerCase());
  const marked = from < 0 ? [text] : [text.slice(0, from), h("mark", null, text.slice(from, from + query.length)), text.slice(from + query.length)];
  return h("button", { class: "chat-row", onclick: () => open(m.chat_id, { id: m.message_id, timestamp: m.timestamp }) },
    h("span", { class: "row-body" },
      h("span", { class: "row-line" }, h("span", { class: "row-name" }, m.chat_name), h("time", null, listTime(m.timestamp))),
      h("span", { class: "row-line" }, h("span", { class: "row-preview" }, marked))));
}

// clearSearch empties the search box. Returns whether there was anything.
export function clearSearch() {
  if (!query) return false;
  el("search").value = query = "";
  renderConversations();
  return true;
}

export function bindChatList(openChat) {
  open = openChat;
  const box = el("search");
  let timer;
  box.addEventListener("input", () => {
    query = box.value.trim();
    renderConversations();
    clearTimeout(timer);
    const asked = query;
    if (asked.length < 2) {
      found = { query: asked, messages: [] };
      renderConversations();
      return;
    }
    timer = setTimeout(async () => {
      const messages = await api("/api/search?q=" + encodeURIComponent(asked)).catch(() => []);
      if (asked !== query) return; // typed on meanwhile
      found = { query: asked, messages };
      renderConversations();
    }, 200);
  });
  // Up and down move between the rows.
  el("conversations").addEventListener("keydown", (e) => {
    const step = { ArrowDown: 1, ArrowUp: -1 }[e.key];
    if (!step) return;
    e.preventDefault();
    const rows = [...el("conversations").querySelectorAll("button")];
    const next = rows[rows.indexOf(document.activeElement) + step];
    if (next) next.focus();
  });
  // "5m" becomes "6m".
  setInterval(renderConversations, 60000);
}
