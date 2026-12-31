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
  await markReadIfFocused();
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

bindChatList(selectChat);
bindFilter(el("chat-filter"));
bindMessagesScroll();
bindComposer();
bindSetup();
bindNewChat(selectChat);

// Keep the daemon banner current without disturbing the chat.
window.addEventListener("focus", markReadIfFocused);
setInterval(loadStatus, 15000);

loadStatus();
loadConversations();
