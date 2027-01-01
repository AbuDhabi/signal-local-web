import { state } from "./state.js";
import { api, el } from "./api.js";

// Deterministic avatar colour from a chat id.
export function avatarColor(chatID) {
  let hash = 0;
  for (let i = 0; i < chatID.length; i++) hash = (hash * 31 + chatID.charCodeAt(i)) >>> 0;
  return "hsl(" + (hash % 360) + " 45% 45%)";
}

export function initials(name, chatID) {
  const label = name || chatID;
  const parts = label.split(/[^A-Za-z0-9]+/).filter(Boolean);
  if (parts.length >= 2) return (parts[0][0] + parts[1][0]).toUpperCase();
  if (parts.length === 1) return parts[0].slice(0, 2).toUpperCase();
  return "?";
}

// Short time: "5m", "Tue", "3 Jan" (roadmap 3.4).
export function shortTime(ts) {
  const d = new Date(ts);
  const now = Date.now();
  const diffMin = Math.floor((now - ts) / 60000);
  if (diffMin < 60) return diffMin + "m";
  if (diffMin < 1440) return d.toLocaleDateString(undefined, { weekday: "short" });
  return d.toLocaleDateString(undefined, { day: "numeric", month: "short" });
}

export function makeAvatar(name, chatID) {
  const div = document.createElement("div");
  div.className = "avatar";
  div.style.background = avatarColor(chatID);
  div.textContent = initials(name, chatID);
  return div;
}

export async function loadConversations() {
  let convs = [];
  try { convs = await (await api("/api/conversations")).json(); } catch (e) { return; }
  state.conversations = convs;
  // Unread total in the page title (roadmap 4.12).
  const total = convs.reduce((sum, c) => sum + (c.unread || 0), 0);
  document.title = total > 0 ? total + " unread — Signal" : "Signal — Local Web";
  for (const c of convs) if (c.type === "self") state.ownUUID = c.chat_id;
  renderConversations();
}

export function renderConversations() {
  const list = el("conversations");
  if (!list) return;
  const scrollTop = list.parentElement ? list.parentElement.scrollTop : 0;
  list.innerHTML = "";
  const q = state.filterText.toLowerCase();
  let archivedHeadingAdded = false;
  for (const c of state.conversations) {
    const hay = ((c.name || "") + " " + c.chat_id + " " + (c.last_text || "")).toLowerCase();
    if (q && !hay.includes(q)) continue;
    if (c.archived && !archivedHeadingAdded) {
      const heading = document.createElement("li");
      heading.className = "archived-heading";
      heading.textContent = "Archived";
      list.appendChild(heading);
      archivedHeadingAdded = true;
    }
    const li = document.createElement("li");
    li.className = "chat-row" + (c.chat_id === state.selectedChat ? " selected" : "");
    li.dataset.chatId = c.chat_id;
    li.setAttribute("role", "button");
    li.tabIndex = 0;
    li.appendChild(makeAvatar(c.name, c.chat_id));
    const body = document.createElement("div");
    body.className = "chat-row-body";
    const name = document.createElement("div");
    name.className = "chat-name";
    name.textContent = c.name || c.chat_id;
    const preview = document.createElement("div");
    preview.className = "chat-preview";
    preview.textContent = c.last_text || "";
    body.append(name, preview);
    const right = document.createElement("div");
    right.className = "chat-row-right";
    const time = document.createElement("div");
    time.className = "chat-time";
    time.textContent = c.last_at ? shortTime(c.last_at) : "";
    right.appendChild(time);
    if (c.unread > 0) {
      const badge = document.createElement("div");
      badge.className = "unread-badge";
      badge.textContent = String(c.unread);
      right.appendChild(badge);
    }
    li.append(body, right);
    li.addEventListener("click", () => {
      if (selectChatFn) selectChatFn(c.chat_id);
    });
    li.addEventListener("keydown", (e) => {
      if (e.key === "Enter" && selectChatFn) selectChatFn(c.chat_id);
      if (e.key === "ArrowDown" || e.key === "ArrowUp") {
        e.preventDefault();
        const rows = Array.from(list.querySelectorAll(".chat-row"));
        const idx = rows.indexOf(li);
        const next = rows[idx + (e.key === "ArrowDown" ? 1 : -1)];
        if (next) next.focus();
      }
    });
    list.appendChild(li);
  }
  if (list.parentElement) list.parentElement.scrollTop = scrollTop;
  loadAvatars(list);
}

// Replace initials with a real avatar when the daemon has one
// (roadmap 5.1); failures keep the initials fallback.
async function loadAvatars(list) {
  for (const li of list.querySelectorAll(".chat-row")) {
    const chatID = li.dataset.chatId;
    const avatarEl = li.querySelector(".avatar");
    if (!chatID || !avatarEl) continue;
    try {
      const res = await api("/api/avatar?chat_id=" + encodeURIComponent(chatID));
      if (!res.ok) continue;
      const blob = await res.blob();
      const img = document.createElement("img");
      img.src = URL.createObjectURL(blob);
      img.alt = "";
      img.className = "avatar avatar-img";
      avatarEl.replaceWith(img);
    } catch (e) { /* initials fallback */ }
  }
}

let selectChatFn = null;
export function bindChatList(fn) { selectChatFn = fn; }

export function bindFilter(input) {
  if (!input) return;
  input.addEventListener("input", () => {
    state.filterText = input.value;
    renderConversations();
  });
}
