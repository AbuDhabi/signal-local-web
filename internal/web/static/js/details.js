import { state } from "./state.js";
import { api, attempt, chatQuery } from "./api.js";
import { el, h, icon, iconButton, avatar, menu, dialog } from "./dom.js";
import { duration } from "./text.js";
import { loadConversations } from "./chatlist.js";
import { redrawComposer } from "./composer.js";
import { pickPeople } from "./newchat.js";

let open = () => {}; // opens a chat
let panelOpen = false;

// setDetails takes over a chat's state as the server answered it and
// redraws everything that depends on it.
export function setDetails(details) {
  if (!details || details.chat_id !== state.chat) return;
  state.details = details;
  renderHeader();
  redrawComposer();
}

// refreshDetails asks for the open chat's state again.
export async function refreshDetails() {
  const chatID = state.chat;
  if (chatID) setDetails(await api("/api/chat-details?" + chatQuery(chatID)).catch(() => null));
}

// renderHeader draws the top of the chat and the panel on the right.
export function renderHeader() {
  const d = state.details;
  const known = d || state.conversations.find((c) => c.chat_id === state.chat);
  document.body.classList.toggle("chat-open", Boolean(state.chat));
  if (!state.chat) return;
  const name = known ? known.name : "…";
  const about = d && [
    d.type === "group" && (d.is_member ? (d.members || []).length + " members" : "You left this group"),
    d.blocked && "Blocked",
    d.muted && "Muted",
    d.expires_in_seconds > 0 && "Messages disappear after " + duration(d.expires_in_seconds),
  ].filter(Boolean).join(" · ");
  el("chat-title").replaceChildren(avatar(state.chat, name), h("span", null, h("strong", null, name), about && h("small", null, about)));
  renderPanel();
}

const setFlag = async (flag, value) => {
  const chatID = state.chat;
  setDetails(await attempt("Could not change this", "/api/chat-state?" + chatQuery(chatID), { [flag]: value }));
  loadConversations();
};

async function setBlocked(blocked) {
  const chatID = state.chat;
  if (blocked) {
    const sure = await dialog("Block " + state.details.name + "?", h("p", null, state.details.type === "group"
      ? "You will not get messages from this group any more."
      : "They cannot write to you any more. They are not told about it."), [["Block", "yes", "danger"]]);
    if (!sure) return;
  }
  setDetails(await attempt(blocked ? "Could not block" : "Could not unblock", "/api/block", { chat_id: chatID, blocked }));
  loadConversations();
}

// actions are the chat's menu. The labels always come from its state.
function actions() {
  const d = state.details;
  if (!d) return [];
  return [
    ["Details", () => showPanel(true)],
    [d.pinned ? "Unpin" : "Pin", () => setFlag("pinned", !d.pinned)],
    [d.muted ? "Unmute" : "Mute", () => setFlag("muted", !d.muted)],
    [d.archived ? "Unarchive" : "Archive", () => setFlag("archived", !d.archived)],
    d.type !== "self" && [d.blocked ? "Unblock" : "Block", () => setBlocked(!d.blocked), d.blocked ? "" : "danger"],
  ];
}

// --- details panel ---

export function showPanel(show) {
  const before = panelOpen;
  panelOpen = show;
  renderPanel();
  if (show) el("details-panel").querySelector("button")?.focus();
  return before;
}

async function changeGroup(what, body) {
  const result = await attempt(what, "/api/group", { chat_id: state.chat, ...body });
  setDetails(result);
  loadConversations();
}

async function rename() {
  const input = h("input", { type: "text", value: state.details.name, "aria-label": "Group name", required: true, maxlength: "100" });
  if (await dialog("Rename group", input, [["Rename", "yes", "primary"]]) && input.value.trim()) {
    changeGroup("Could not rename the group", { action: "rename", name: input.value.trim() });
  }
}

async function addMembers() {
  const there = new Set((state.details.members || []).map((m) => m.id));
  const chosen = await pickPeople("Add members", "Add", false, (p) => !there.has(p.id));
  if (chosen) changeGroup("Could not add them", { action: "add", members: chosen.members });
}

async function leave() {
  const sure = await dialog("Leave this group?", h("p", null, "You will not get its messages any more. What is here stays."), [["Leave", "yes", "danger"]]);
  if (sure) changeGroup("Could not leave the group", { action: "leave" });
}

function renderPanel() {
  const panel = el("details-panel");
  const d = state.details;
  panel.hidden = !panelOpen || !state.chat;
  if (panel.hidden || !d) {
    panel.replaceChildren();
    return;
  }
  const group = d.type === "group";
  panel.replaceChildren(...[
    iconButton("close", "Close details", () => {
      showPanel(false);
      el("chat-title").focus();
    }),
    h("div", { class: "details-top" }, avatar(d.chat_id, d.name, true), h("h2", null, d.name),
      d.number && h("p", null, d.number), d.about && h("p", { class: "about" }, d.about)),
    d.type !== "self" && h("p", { class: "fact" }, icon("timer"), "Disappearing messages: " + duration(d.expires_in_seconds)),
    group && d.is_member && h("div", { class: "details-actions" },
      h("button", { class: "btn", onclick: addMembers }, "Add members"),
      h("button", { class: "btn", onclick: rename }, "Rename"),
      h("button", { class: "btn danger", onclick: leave }, "Leave group")),
    group && h("h3", null, (d.members || []).length + " members"),
    group && h("ul", { class: "people" }, (d.members || []).map((m) => h("li", null,
      h("button", { class: "person", disabled: m.self, onclick: () => open(m.id) }, avatar(m.id, m.name),
        h("span", null, m.name, m.admin && h("small", null, "Admin")))))),
  ].filter(Boolean));
}

export function bindDetails(openChat) {
  open = openChat;
  el("chat-title").addEventListener("click", () => showPanel(!panelOpen));
  el("chat-menu").append(icon("more"));
  el("chat-menu").addEventListener("click", () => menu(el("chat-menu"), "Chat", actions()));
}
