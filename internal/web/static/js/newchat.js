import { state } from "./state.js";
import { api, attempt } from "./api.js";
import { el, h, icon, iconButton, avatar, dialog, toast } from "./dom.js";

const matches = (p, q) => (p.name + " " + (p.number || "")).toLowerCase().includes(q.toLowerCase());
const contacts = () => state.people.filter((p) => !p.self && !p.hidden && p.name !== "Unknown");

// pickPeople asks for some contacts, and for a name too when withName.
// Resolves to {name, members} or null.
export async function pickPeople(title, button, withName, filter = () => true) {
  const people = contacts().filter(filter);
  const chosen = new Set();
  const name = h("input", { type: "text", placeholder: "Group name", "aria-label": "Group name", maxlength: "100" });
  const search = h("input", { type: "search", placeholder: "Search contacts", "aria-label": "Search contacts" });
  const rows = people.map((p) => ({
    p,
    node: h("li", null, h("label", { class: "person" },
      h("input", { type: "checkbox", onchange: (e) => (e.target.checked ? chosen.add(p.id) : chosen.delete(p.id)) }),
      avatar(p.id, p.name), h("span", null, p.name, p.number && h("small", null, p.number)))),
  }));
  search.addEventListener("input", () => {
    for (const { p, node } of rows) node.hidden = !matches(p, search.value.trim());
  });
  const body = h("div", { class: "picker" }, withName && name, people.length > 8 && search,
    people.length ? h("ul", { class: "people" }, rows.map((r) => r.node)) : h("p", null, "There is nobody to add."));
  const check = () => {
    const problem = withName && !name.value.trim() ? "Give the group a name." : !chosen.size ? "Choose someone first." : "";
    if (problem) toast(problem);
    return !problem;
  };
  const done = await dialog(title, body, [[button, "yes", "primary"]], { check });
  return done ? { name: name.value.trim(), members: [...chosen] } : null;
}

let openChat = () => {};
let groups = [];
const search = h("input", { type: "search", placeholder: "Name or phone number", "aria-label": "Name or phone number", oninput: render });
const list = h("ul", { class: "people" });

// showNewChat opens or closes the list of people to write to, in place
// of the chat list. Returns whether it was open.
export function showNewChat(show) {
  const panel = el("new-chat-panel");
  const before = !panel.hidden;
  panel.hidden = !show;
  el("chat-list").hidden = show;
  if (show) {
    search.value = "";
    render();
    search.focus();
    api("/api/groups").then((result) => {
      groups = result;
      render();
    }, () => {});
  } else if (before) {
    el("new-chat-btn").focus();
  }
  return before;
}

function choose(chatID) {
  showNewChat(false);
  openChat(chatID);
}

export async function newGroup() {
  const chosen = await pickPeople("New group", "Create", true);
  if (!chosen) return;
  const group = await attempt("Could not create the group", "/api/group", { action: "create", ...chosen });
  if (group) choose(group.chat_id);
}

async function lookUp(number, button) {
  button.disabled = true;
  const st = await attempt("Could not look up the number", "/api/user-status?number=" + encodeURIComponent(number));
  button.disabled = false;
  if (!st) return;
  if (st.isRegistered && st.uuid) choose(st.uuid);
  else toast(number + " is not on Signal.");
}

function render() {
  const heading = (text) => h("li", { class: "heading" }, text);
  const row = (picture, name, about, onclick) => h("li", null, h("button", { class: "person", onclick },
    picture, h("span", null, name, about && h("small", null, about))));
  const plain = (name) => h("span", { class: "avatar plain" }, icon(name));
  const person = (p) => row(avatar(p.id, p.name), p.name, p.number, () => choose(p.id));

  const q = search.value.trim();
  const number = q.replace(/[\s()./-]/g, "");
  const people = state.people.filter((p) => p.self).map((p) => ({ ...p, name: "Note to Self" })).concat(contacts()).filter((p) => matches(p, q));
  const inGroups = groups.filter((g) => matches(g, q));
  const rows = [];
  if (!q) rows.push(row(plain("group"), "New group", "", newGroup));
  if (/^\+[1-9]\d{7,14}$/.test(number)) {
    if (!people.some((p) => p.number === number)) rows.push(row(plain("search"), "Find " + number, "", (e) => lookUp(number, e.currentTarget)));
  } else if (/^\d{6,}$/.test(number)) {
    rows.push(heading("Start the number with + and the country code."));
  }
  if (people.length) rows.push(heading("Contacts"), ...people.map(person));
  if (inGroups.length) rows.push(heading("Groups"), ...inGroups.map(person));
  if (!rows.length) rows.push(heading("Nobody found"));
  list.replaceChildren(...rows);
}

export function bindNewChat(open) {
  openChat = open;
  el("new-chat-panel").append(h("header", { class: "pane-header" }, iconButton("back", "Back", () => showNewChat(false)), h("h1", null, "New chat")), search, list);
  el("new-chat-btn").append(icon("compose"));
  el("new-chat-btn").addEventListener("click", () => showNewChat(true));
}
