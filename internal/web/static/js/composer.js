import { state } from "./state.js";
import { api, el, postJSON, setResult } from "./api.js";
import { loadConversations } from "./chatlist.js";
import { loadMessages } from "./messages.js";

function sendTyping(chatID, stop) {
  if (!chatID) return;
  api("/api/typing", { method: "POST", body: JSON.stringify({ chat_id: chatID, stop }) }).catch(() => {});
}

function autogrow(textarea) {
  textarea.style.height = "auto";
  textarea.style.height = Math.min(textarea.scrollHeight, 200) + "px";
}

function saveDraft(chatID, text) {
  if (!chatID) return;
  if (state.draftTimer) clearTimeout(state.draftTimer);
  state.draftTimer = setTimeout(() => {
    api("/api/chat-state?chat_id=" + encodeURIComponent(chatID), {
      method: "POST",
      body: JSON.stringify({ draft: text }),
    }).catch(() => { /* draft is best-effort */ });
  }, 300);
}

export async function loadDraft(chatID) {
  const textarea = el("send-text");
  if (!textarea || !chatID) return;
  try {
    const cs = await (await api("/api/chat-state?chat_id=" + encodeURIComponent(chatID))).json();
    textarea.value = cs.draft || "";
    autogrow(textarea);
  } catch (e) { /* no draft */ }
}

export function bindComposer() {
  const form = el("send-form");
  const textarea = el("send-text");
  if (!form || !textarea) return;
  textarea.addEventListener("input", () => {
    autogrow(textarea);
    saveDraft(state.selectedChat, textarea.value);
    // At most one typing start every 10s; stop when cleared.
    const now = Date.now();
    if (textarea.value.trim()) {
      if (now - state.typingLastSent >= 10000) {
        state.typingLastSent = now;
        state.typingActive = true;
        sendTyping(state.selectedChat, false);
      }
    } else if (state.typingActive) {
      state.typingActive = false;
      sendTyping(state.selectedChat, true);
    }
  });
  textarea.addEventListener("keydown", (e) => {
    if (e.isComposing) return;
    if (e.key === "Enter" && !e.shiftKey) {
      e.preventDefault();
      form.requestSubmit();
    }
  });
  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    if (!state.selectedChat) {
      setResult("send-result", "Select a conversation first", false);
      return;
    }
    const text = textarea.value.trim();
    if (!text) return;
    state.typingActive = false;
    sendTyping(state.selectedChat, true);
    try {
      await postJSON("/api/send", { chat_id: state.selectedChat, text });
      textarea.value = "";
      autogrow(textarea);
      await api("/api/chat-state?chat_id=" + encodeURIComponent(state.selectedChat), {
        method: "POST", body: JSON.stringify({ draft: "" }),
      }).catch(() => {});
      await loadMessages({ preserve: true });
      await loadConversations();
    } catch (err) {
      setResult("send-result", "Error: " + err.message, false);
    }
  });
}
