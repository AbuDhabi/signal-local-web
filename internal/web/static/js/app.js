import { state, setting, conversation } from "./state.js";
import { api, merged, chatQuery } from "./api.js";
import { el, icon, menu, forgetPictures, newPicture } from "./dom.js";
import { bindChatList, loadConversations, renderConversations, clearSearch } from "./chatlist.js";
import { bindMessages, openMessages, refreshMessages, showMessage, setTyping, atEnd, render } from "./messages.js";
import { bindComposer, openComposer, stopTyping, cancelBar } from "./composer.js";
import { bindDetails, setDetails, refreshDetails, renderHeader, showPanel } from "./details.js";
import { bindNewChat, showNewChat, newGroup } from "./newchat.js";
import { bindSetup, loadStatus, connected } from "./setup.js";
import { openSettings, notificationsOn } from "./settings.js";

// openChat shows a chat; with a target ({id, timestamp}) at that message.
async function openChat(chatID, target) {
  if (chatID === state.chat) {
    if (target) showMessage(target);
    return;
  }
  stopTyping();
  state.chat = chatID;
  state.details = null;
  renderHeader();
  renderConversations();
  openComposer(chatID);
  // Details first where possible: they have the name and the draft.
  api("/api/chat-details?" + chatQuery(chatID)).then((details) => {
    if (state.chat !== chatID) return;
    setDetails(details);
    openComposer(chatID, details.draft);
  }, () => {});
  if (matchMedia("(min-width: 720px)").matches) el("send-text").focus();
  await openMessages(chatID, target);
  if (state.chat === chatID) markRead(true);
}

function closeChat() {
  const chatID = state.chat;
  stopTyping();
  state.chat = state.details = null;
  showPanel(false);
  renderHeader();
  renderConversations();
  const row = el("conversations").querySelector('[data-chat="' + CSS.escape(chatID) + '"]');
  (row || el("search")).focus();
}

// markRead marks the open chat read when someone is looking at its end.
function markRead(opened) {
  const c = conversation(state.chat);
  if (!c || !c.unread || !document.hasFocus() || (!opened && !atEnd())) return;
  api("/api/read", { chat_id: state.chat }).catch(() => {}); // the next time
}

function notify(chatID) {
  if (document.hasFocus() || !notificationsOn()) return;
  const c = conversation(chatID);
  const n = new Notification(c ? c.name : "Signal", { body: "New message", tag: chatID, icon: "/static/icon.svg" });
  n.onclick = () => {
    window.focus();
    openChat(chatID);
    n.close();
  };
}

const loadNames = merged(async () => {
  try {
    state.people = await api("/api/contacts");
  } catch (e) {
    return;
  }
  state.names = new Map();
  for (const p of state.people) for (const id of [p.id, p.number]) if (id) state.names.set(id, p.name);
  forgetPictures();
  loadConversations();
  refreshDetails();
  render();
});

async function refreshAll() {
  await loadStatus();
  await Promise.all([loadNames(), loadConversations(), refreshMessages()]);
  markRead();
}

async function onEvent(event) {
  switch (event.kind) {
    case "typing": setTyping(event.chat_id, event.author, Boolean(event.typing)); return;
    case "picture": newPicture(event.chat_id); return;
    case "status": loadStatus(); return;
    case "names": await loadStatus(); loadNames(); return;
    case "chat":
      await Promise.all([loadConversations(), event.chat_id === state.chat && refreshMessages()]);
      if (event.new) notify(event.chat_id);
      if (event.chat_id === state.chat) markRead();
  }
}

// listen follows the server's events. Every new connection refreshes
// everything, because something may have been missed.
function listen() {
  const events = new EventSource("/api/events");
  events.addEventListener("open", refreshAll);
  events.addEventListener("message", (e) => onEvent(JSON.parse(e.data)));
  events.addEventListener("error", () => {
    connected(false);
    if (events.readyState === EventSource.CLOSED) setTimeout(listen, 3000); // the browser gave up
  });
}

bindChatList(openChat);
bindMessages(() => markRead());
bindComposer();
bindDetails(openChat);
bindNewChat(openChat);
bindSetup();

el("back-btn").append(icon("back"));
el("back-btn").addEventListener("click", closeChat);
el("main-menu").append(icon("more"));
el("main-menu").addEventListener("click", () => menu(el("main-menu"), "Menu", [["New group", newGroup], ["Settings", openSettings]]));
el("jump-newest").append(icon("down"));
window.addEventListener("focus", () => markRead());

document.addEventListener("keydown", (e) => {
  // Menus and dialogs handle their own Escape.
  if (document.querySelector("dialog[open], .popup")) return;
  const writing = ["INPUT", "TEXTAREA", "SELECT"].includes(document.activeElement.tagName);
  if (e.key === "Escape") {
    // One thing at a time, the innermost first.
    cancelBar() || showPanel(false) || showNewChat(false) || clearSearch();
  } else if (((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k") || (e.key === "/" && !writing)) {
    e.preventDefault();
    showNewChat(false);
    el("search").focus();
  }
});

listen();
