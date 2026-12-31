import { state } from "./state.js";
import { el } from "./api.js";
import { bindChatList, bindFilter, loadConversations } from "./chatlist.js";
import { bindMessagesScroll, loadMessages } from "./messages.js";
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
    try { chatID = JSON.parse(e.data).chat_id || ""; } catch (err) { /* legacy ping */ }
    if (chatID && chatID !== state.selectedChat) {
      await loadConversations();
      return;
    }
    await loadConversations();
    if (state.selectedChat) await loadMessages({ preserve: true });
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
setInterval(loadStatus, 15000);

loadStatus();
loadConversations();
