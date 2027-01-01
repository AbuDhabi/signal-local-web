import { state } from "./state.js";
import { api, el } from "./api.js";
import { loadConversations } from "./chatlist.js";

async function toggleFlag(key, btn) {
  if (!state.selectedChat) return;
  const conv = state.conversations.find((c) => c.chat_id === state.selectedChat);
  const next = !(conv ? conv[key] : false);
  try {
    await api("/api/chat-state?chat_id=" + encodeURIComponent(state.selectedChat), {
      method: "POST",
      body: JSON.stringify({ [key]: next }),
    });
    await loadConversations();
  } catch (e) { /* flag is best-effort */ }
  if (btn) btn.setAttribute("aria-pressed", String(next));
}

export function refreshFlagButtons() {
  const conv = state.conversations.find((c) => c.chat_id === state.selectedChat);
  const set = (id, val) => {
    const b = el(id);
    if (b) {
      b.setAttribute("aria-pressed", String(Boolean(val)));
      b.textContent = id === "pin-btn" ? (val ? "Unpin" : "Pin")
        : id === "mute-btn" ? (val ? "Unmute" : "Mute")
        : (val ? "Unarchive" : "Archive");
    }
  };
  set("pin-btn", conv && conv.pinned);
  set("mute-btn", conv && conv.muted);
  set("archive-btn", conv && conv.archived);
}

export function bindChatFlags() {
  const pin = el("pin-btn");
  const mute = el("mute-btn");
  const archive = el("archive-btn");
  if (pin) pin.addEventListener("click", () => toggleFlag("pinned", pin));
  if (mute) mute.addEventListener("click", () => toggleFlag("muted", mute));
  if (archive) archive.addEventListener("click", () => toggleFlag("archived", archive));
}
