import { state } from "./state.js";
import { api, el } from "./api.js";

// Mark the selected chat read when the window is focused: the
// server advances last-read and sends one receipt per author.
async function markReadIfFocused() {
  if (!state.selectedChat || !document.hasFocus()) return;
  try {
    await api("/api/read", { method: "POST", body: JSON.stringify({ chat_id: state.selectedChat }) });
  } catch (e) { /* read marking is best-effort */ }
}
import { bindChatList, bindFilter, loadConversations } from "./chatlist.js";
import { bindMessagesScroll, loadMessages, showTyping, hideTyping } from "./messages.js";
import { bindComposer, loadDraft } from "./composer.js";
import { bindSetup, loadStatus } from "./setup.js";
import { bindNewChat } from "./newchat.js";
import { bindDetails, closeDetails } from "./details.js";
import { bindChatFlags, refreshFlagButtons } from "./chatflags.js";
import { bindSearch } from "./search.js";
import { bindSettings } from "./settings.js";

export async function selectChat(chatID) {
  state.selectedChat = chatID;
  document.body.classList.add("chat-open");
  await loadConversations();
  const found = state.conversations.find((c) => c.chat_id === chatID);
  state.chatType = found ? found.type || "" : "";
  el("peer-heading").textContent = found ? (found.name || chatID) : chatID;
  el("chat-type").textContent = state.chatType === "group" ? "Group" : state.chatType === "self" ? "Note to Self" : "";
  await loadMessages({ initial: true });
  await loadDraft(chatID);
  refreshFlagButtons();
  await markReadIfFocused();
}

function notifyNewMessage(chatID) {
  if (!state.notificationsEnabled || !document.hidden || !("Notification" in window)) return;
  const conv = state.conversations.find((c) => c.chat_id === chatID);
  if (conv && conv.muted) return;
  if (Notification.permission !== "granted") return;
  const n = new Notification(conv ? (conv.name || chatID) : chatID, { body: "New message" });
  n.onclick = () => { selectChat(chatID); };
}

async function bindNotifications() {
  const btn = el("notifications-btn");
  if (!btn) return;
  try { state.notificationsEnabled = localStorage.getItem("notifications") === "1"; } catch (e) { /* no storage */ }
  btn.textContent = state.notificationsEnabled ? "Notifications on" : "Enable notifications";
  btn.setAttribute("aria-pressed", String(state.notificationsEnabled));
  btn.addEventListener("click", async () => {
    if (state.notificationsEnabled) {
      state.notificationsEnabled = false;
      try { localStorage.setItem("notifications", "0"); } catch (e) { /* no storage */ }
    } else {
      if ("Notification" in window && Notification.permission === "granted") {
        state.notificationsEnabled = true;
      } else if ("Notification" in window) {
        try { state.notificationsEnabled = (await Notification.requestPermission()) === "granted"; } catch (e) { state.notificationsEnabled = false; }
      }
      if (state.notificationsEnabled) {
        try { localStorage.setItem("notifications", "1"); } catch (e) { /* no storage */ }
      }
    }
    btn.textContent = state.notificationsEnabled ? "Notifications on" : "Enable notifications";
    btn.setAttribute("aria-pressed", String(state.notificationsEnabled));
  });
}

async function refreshAll() {
  await loadStatus();
  await loadConversations();
  if (state.selectedChat) await loadMessages({ preserve: true });
}

try {
  const events = new EventSource("/api/events");
  // A (re)connection refreshes everything, including after a
  // reconnect where events may have been missed.
  events.addEventListener("open", refreshAll);
  events.addEventListener("message", async (e) => {
    let chatID = "";
    try {
      const ev = JSON.parse(e.data);
      chatID = ev.chat_id || "";
      if (ev.typing_action === "STARTED") showTyping(chatID, ev.typing_author || "");
      else if (ev.typing_action === "STOPPED") hideTyping();
      if (ev.typing_action) return; // typing only updates the indicator
    } catch (err) { /* legacy ping */ }
    if (chatID) notifyNewMessage(chatID);
    if (chatID && chatID !== state.selectedChat) {
      await loadConversations();
      return;
    }
    await loadConversations();
    if (state.selectedChat) {
      await loadMessages({ preserve: true });
      await markReadIfFocused();
    }
  });
} catch (e) { /* polling fallback: refresh button */ }

el("refresh").addEventListener("click", refreshAll);
el("back-btn").addEventListener("click", () => {
  document.body.classList.remove("chat-open");
});

bindNotifications();
bindDetails();
bindChatFlags();
bindSearch(selectChat);
bindSettings();
bindChatList(selectChat);
bindFilter(el("chat-filter"));
bindMessagesScroll();
bindComposer();
bindSetup();
bindNewChat(selectChat);

// Keep the daemon banner current without disturbing the chat.
window.addEventListener("focus", markReadIfFocused);

// Keyboard (roadmap 5.8): Escape closes panels, Ctrl/Cmd+K
// focuses search, "/" focuses the chat filter.
document.addEventListener("keydown", (e) => {
  if (e.key === "Escape") {
    closeDetails();
    const settings = el("settings-panel");
    if (settings) settings.classList.add("hidden");
    const panel = el("new-chat-panel");
    if (panel) panel.classList.add("hidden");
    return;
  }
  const typing = document.activeElement && ["INPUT", "TEXTAREA", "SELECT"].includes(document.activeElement.tagName);
  if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k") {
    e.preventDefault();
    const search = el("global-search");
    if (search) search.focus();
  } else if (e.key === "/" && !typing) {
    e.preventDefault();
    const filter = el("chat-filter");
    if (filter) filter.focus();
  }
});
setInterval(loadStatus, 15000);

loadStatus();
loadConversations();
