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
  const block = el("block-btn");
  if (block) {
    block.addEventListener("click", async () => {
      if (!state.selectedChat) return;
      let blocked = false;
      try {
        const d = await (await api("/api/chat-details?chat_id=" + encodeURIComponent(state.selectedChat))).json();
        blocked = Boolean(d.is_blocked);
      } catch (e) { /* default to blocking */ }
      const next = !blocked;
      if (!window.confirm(next ? "Block this chat?" : "Unblock this chat?")) return;
      try {
        await api("/api/block", { method: "POST", body: JSON.stringify({ chat_id: state.selectedChat, blocked: next }) });
        block.textContent = next ? "Unblock" : "Block";
      } catch (e) { /* block failed */ }
    });
  }
}
