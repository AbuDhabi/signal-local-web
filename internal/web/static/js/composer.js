import { state } from "./state.js";
import { api, el, postJSON, setResult } from "./api.js";
import { loadConversations } from "./chatlist.js";
import { loadMessages } from "./messages.js";

export function renderReplyBar() {
  const bar = el("reply-bar");
  if (!bar) return;
  if (!state.replyQuote) {
    bar.hidden = true;
    return;
  }
  bar.hidden = false;
  el("reply-bar-text").textContent = "Replying to: " + (state.replyQuote.text || "[message]");
}

export function setReplyQuote(quote) {
  state.replyQuote = quote;
  renderReplyBar();
}

function renderPreviews() {
  const box = el("attachment-previews");
  if (!box) return;
  box.innerHTML = "";
  for (const entry of state.pendingAttachments) {
    const row = document.createElement("div");
    row.className = "attachment-preview";
    if (entry.file.type.startsWith("image/")) {
      const img = document.createElement("img");
      img.src = entry.url;
      img.alt = entry.file.name;
      img.className = "attachment-preview-img";
      row.appendChild(img);
    }
    const name = document.createElement("span");
    name.textContent = entry.file.name;
    row.appendChild(name);
    const remove = document.createElement("button");
    remove.type = "button";
    remove.textContent = "Remove";
    remove.setAttribute("aria-label", "Remove " + entry.file.name);
    remove.addEventListener("click", () => {
      URL.revokeObjectURL(entry.url);
      state.pendingAttachments = state.pendingAttachments.filter((e) => e !== entry);
      renderPreviews();
    });
    row.appendChild(remove);
    box.appendChild(row);
  }
}

function addFiles(files) {
  for (const file of files) {
    if (file.size > 100 * 1024 * 1024) continue; // 100 MB limit
    state.pendingAttachments.push({ file, url: URL.createObjectURL(file) });
  }
  renderPreviews();
}

async function uploadPending() {
  const names = [];
  for (const entry of state.pendingAttachments) {
    const fd = new FormData();
    fd.append("file", entry.file);
    const res = await fetch("/api/upload", { method: "POST", body: fd });
    if (!res.ok) throw new Error("upload failed");
    names.push((await res.json()).filename);
  }
  return names;
}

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
  const cancel = el("reply-cancel");
  if (cancel) cancel.addEventListener("click", () => setReplyQuote(null));
  const form = el("send-form");
  const textarea = el("send-text");
  if (!form || !textarea) return;
  const fileInput = el("attach-file");
  if (fileInput) {
    fileInput.addEventListener("change", () => {
      if (fileInput.files) addFiles(fileInput.files);
      fileInput.value = "";
    });
  }
  const view = el("chat-view");
  if (view) {
    view.addEventListener("dragover", (e) => e.preventDefault());
    view.addEventListener("drop", (e) => {
      e.preventDefault();
      if (e.dataTransfer && e.dataTransfer.files) addFiles(e.dataTransfer.files);
    });
  }
  textarea.addEventListener("paste", (e) => {
    const files = e.clipboardData ? Array.from(e.clipboardData.files || []) : [];
    if (files.length) addFiles(files);
  });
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
    if (!text && !state.pendingAttachments.length) return;
    state.typingActive = false;
    sendTyping(state.selectedChat, true);
    try {
      const attachments = await uploadPending();
      const body = { chat_id: state.selectedChat, text, attachments };
      if (state.replyQuote) {
        body.quote = {
          id: state.replyQuote.id,
          authorUuid: state.replyQuote.author,
          text: state.replyQuote.text,
        };
        state.replyQuote = null;
        renderReplyBar();
      }
      await postJSON("/api/send", body);
      for (const entry of state.pendingAttachments) URL.revokeObjectURL(entry.url);
      state.pendingAttachments = [];
      renderPreviews();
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
