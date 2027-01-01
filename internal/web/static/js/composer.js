import { state, personName } from "./state.js";
import { api, attempt, chatQuery } from "./api.js";
import { el, h, icon, iconButton, toast } from "./dom.js";
import { summary, textOf, scrollToEnd } from "./messages.js";

const MAX_FILE = 100 * 1024 * 1024;
const MAX_TEXT = 64 * 1024; // bytes

// What is being written, per chat, so that nothing follows along into
// another one: {chat, text, files: [{file, url, name}], quote, editing}.
const composers = new Map();

function composer(chatID = state.chat) {
  if (!composers.has(chatID)) {
    composers.set(chatID, { chat: chatID, text: "", files: [], quote: null, editing: null, busy: 0, queue: Promise.resolve(), saved: Promise.resolve() });
  }
  return composers.get(chatID);
}

const input = () => el("send-text");

// openComposer shows what belongs to the chat now open. The draft saved
// on the server counts only the first time.
export function openComposer(chatID, draft) {
  const c = composer(chatID);
  if (draft !== undefined && !c.opened) {
    c.opened = true;
    c.text = c.text || draft;
  }
  show(c);
}

// show draws a composer if its chat is the open one.
function show(c) {
  if (!c || c.chat !== state.chat) return;
  const details = state.details;
  const blocked = Boolean(details && details.blocked);
  const left = Boolean(details && !details.is_member);
  el("send-form").hidden = blocked || left;
  const notice = el("composer-notice");
  notice.hidden = !blocked && !left;
  notice.textContent = left ? "You are not in this group any more, so you cannot write here."
    : "You blocked this chat. Unblock it in the menu to write here.";

  if (input().value !== c.text) input().value = c.text;
  autogrow();
  const about = c.editing || c.quote;
  const bar = el("composer-bar");
  bar.hidden = !about;
  if (about) {
    bar.replaceChildren(icon(c.editing ? "edit" : "reply"),
      h("div", null, h("strong", null, c.editing ? "Editing message" : "Reply to " + personName(about.author)), h("span", null, summary(about))),
      iconButton("close", c.editing ? "Cancel editing" : "Cancel reply", cancelBar));
  }
  el("attach-btn").hidden = Boolean(c.editing);
  el("upload-status").hidden = !c.busy;
  el("upload-status").textContent = c.busy === 1 ? "Uploading a file…" : "Uploading " + c.busy + " files…";
  el("attachment-previews").replaceChildren(...c.files.map((entry) => h("div", { class: "preview" },
    entry.file.type.startsWith("image/") ? h("img", { src: entry.url, alt: "" }) : icon("file"),
    h("span", null, entry.file.name),
    iconButton("close", "Remove " + entry.file.name, () => {
      URL.revokeObjectURL(entry.url);
      c.files = c.files.filter((other) => other !== entry);
      show(c);
      input().focus();
    }))));
}

export const redrawComposer = () => show(composers.get(state.chat));

function autogrow() {
  const node = input();
  node.style.height = "auto";
  const wanted = node.scrollHeight + node.offsetHeight - node.clientHeight;
  node.style.height = Math.min(wanted, 200) + "px";
  node.style.overflowY = wanted > 200 ? "auto" : "hidden";
}

export function startReply(m) {
  const c = composer();
  if (c.editing) stopEditing(c);
  c.quote = m;
  show(c);
  input().focus();
}

export function startEdit(m) {
  const c = composer();
  if (!c.editing) c.before = c.text;
  c.editing = m;
  c.text = textOf(m);
  show(c);
  input().focus();
}

function stopEditing(c) {
  c.editing = null;
  c.text = c.before || "";
}

// cancelBar ends editing or replying. Returns whether there was either.
export function cancelBar() {
  const c = composers.get(state.chat);
  if (!c || (!c.editing && !c.quote)) return false;
  if (c.editing) stopEditing(c);
  else c.quote = null;
  show(c);
  input().focus();
  return true;
}

function addFiles(files) {
  const c = composer();
  if (c.editing || el("send-form").hidden) return;
  for (const file of files) {
    if (file.size > MAX_FILE) toast("“" + file.name + "” is larger than 100 MB and was not added.");
    else c.files.push({ file, url: URL.createObjectURL(file) });
  }
  show(c);
  input().focus();
}

// --- drafts ---

function saveDraft(c, now) {
  clearTimeout(c.draftTimer);
  const save = () => {
    // One after another, so that an old draft never overwrites a new one.
    c.saved = c.saved.then(() => api("/api/chat-state?" + chatQuery(c.chat), { draft: c.editing ? c.before || "" : c.text }).catch(() => {}));
  };
  if (now) save();
  else c.draftTimer = setTimeout(save, 500);
}

// --- typing indicator ---

let typing = null; // {chat, sent}: we told that chat that we are typing

function tellTyping(active) {
  const chat = state.chat;
  if (typing && (!active || typing.chat !== chat)) {
    api("/api/typing", { chat_id: typing.chat, stop: true }).catch(() => {});
    typing = null;
  }
  if (!active || (typing && Date.now() - typing.sent < 10000)) return;
  if (!state.details || state.details.type === "self") return;
  typing = { chat, sent: Date.now() };
  api("/api/typing", { chat_id: chat, stop: false }).catch(() => {});
}

export const stopTyping = () => tellTyping(false);

// --- sending ---

function submit() {
  const c = composer();
  const text = c.text.trim();
  if (new Blob([text]).size > MAX_TEXT) {
    toast("This message is too long.");
    return;
  }
  if (c.editing) {
    if (text) sendEdit(c, text);
    return;
  }
  if (!text && !c.files.length) return;
  // Taken out of the composer at once: it is free for the next message,
  // and a second Enter finds nothing to send.
  const job = { text, files: c.files, quote: c.quote };
  c.text = "";
  c.files = [];
  c.quote = null;
  tellTyping(false);
  saveDraft(c, true);
  show(c);
  scrollToEnd();
  // In order: a message waits for the one before it.
  c.queue = c.queue.then(() => deliver(c, job));
}

async function deliver(c, job) {
  try {
    c.busy = job.files.length;
    show(c);
    for (const entry of job.files) {
      if (!entry.name) {
        const form = new FormData();
        form.append("file", entry.file, entry.file.name || "file");
        entry.name = (await api("/api/upload", form)).filename;
      }
      c.busy--;
      show(c);
    }
    await api("/api/send", {
      chat_id: c.chat,
      text: job.text,
      attachments: job.files.map((entry) => entry.name),
      quote_id: job.quote ? job.quote.id : "",
    });
  } catch (e) {
    c.busy = 0;
    if (!e.data || !e.data.stored) {
      // It is not in the chat, so it goes back where it came from.
      if (c.editing) c.before = [job.text, c.before].filter(Boolean).join("\n");
      else c.text = [job.text, c.text].filter(Boolean).join("\n");
      c.files = job.files.concat(c.files);
      c.quote = c.quote || job.quote;
      saveDraft(c);
      show(c);
      toast("Not sent: " + e.message);
      return;
    }
    // The chat shows it as "not sent", with a button to try again.
    if (c.chat !== state.chat) toast("A message was not sent: " + e.message);
  }
  for (const entry of job.files) URL.revokeObjectURL(entry.url);
}

async function sendEdit(c, text) {
  const m = c.editing;
  stopEditing(c);
  tellTyping(false);
  show(c);
  if (text === textOf(m)) return;
  const done = await attempt("Could not change the message", "/api/edit", { message_id: m.id, text });
  if (!done && !c.editing) { // let them try again
    c.before = c.text;
    c.editing = m;
    c.text = text;
    show(c);
  }
}

export function bindComposer() {
  const form = el("send-form");
  const files = el("attach-file");
  el("attach-btn").append(icon("attach"));
  el("send-btn").append(icon("send"));
  el("attach-btn").addEventListener("click", () => files.click());
  files.addEventListener("change", () => {
    addFiles([...files.files]);
    files.value = "";
  });
  const view = el("chat-view");
  view.addEventListener("dragover", (e) => e.preventDefault());
  view.addEventListener("drop", (e) => {
    e.preventDefault();
    if (state.chat) addFiles([...e.dataTransfer.files]);
  });
  input().addEventListener("paste", (e) => {
    const pasted = [...e.clipboardData.files];
    if (!pasted.length) return;
    e.preventDefault();
    addFiles(pasted);
  });
  input().addEventListener("input", () => {
    const c = composer();
    c.text = input().value;
    autogrow();
    if (!c.editing) saveDraft(c);
    tellTyping(Boolean(c.text.trim()));
  });
  input().addEventListener("keydown", (e) => {
    if (e.key === "Enter" && !e.shiftKey && !e.isComposing) {
      e.preventDefault();
      submit();
    }
  });
  form.addEventListener("submit", (e) => {
    e.preventDefault();
    submit();
    input().focus();
  });
}
