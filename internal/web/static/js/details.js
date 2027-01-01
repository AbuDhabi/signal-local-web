import { state } from "./state.js";
import { api, el } from "./api.js";

function memberName(m) {
  return state.contactNames.get(m.uuid || "") || state.contactNames.get(m.number || "") || m.number || m.uuid || "Unknown";
}

export async function openDetails(chatID) {
  const panel = el("details-panel");
  if (!panel) return;
  panel.classList.remove("hidden");
  const body = el("details-body");
  body.innerHTML = "";
  try {
    const d = await (await api("/api/chat-details?chat_id=" + encodeURIComponent(chatID))).json();
    const heading = document.createElement("h3");
    heading.textContent = d.name || chatID;
    body.appendChild(heading);
    const add = (label, value) => {
      if (!value) return;
      const p = document.createElement("p");
      const strong = document.createElement("strong");
      strong.textContent = label + ": ";
      p.append(strong, document.createTextNode(String(value)));
      body.appendChild(p);
    };
    add("Type", d.type);
    add("Number", d.number);
    add("About", d.about);
    add("Description", d.description);
    if (d.is_blocked) add("Blocked", "yes");
    if (d.type === "group") {
      const groupID = chatID.slice("group:".length);
      const rename = document.createElement("button");
      rename.type = "button";
      rename.textContent = "Rename group";
      rename.setAttribute("aria-label", "Rename group");
      rename.addEventListener("click", async () => {
        const name = window.prompt("New group name", d.name || "");
        if (!name || !name.trim()) return;
        try {
          await api("/api/group", { method: "POST", body: JSON.stringify({ action: "rename", group_id: groupID, name: name.trim() }) });
          openDetails(chatID);
        } catch (e) { /* rename failed */ }
      });
      const leave = document.createElement("button");
      leave.type = "button";
      leave.textContent = "Leave group";
      leave.setAttribute("aria-label", "Leave group");
      leave.addEventListener("click", async () => {
        if (!window.confirm("Leave this group?")) return;
        try {
          await api("/api/group", { method: "POST", body: JSON.stringify({ action: "leave", group_id: groupID }) });
          closeDetails();
        } catch (e) { /* leave failed */ }
      });
      body.append(rename, leave);
    }
    if (d.members && d.members.length) {
      const h = document.createElement("h4");
      h.textContent = "Members";
      body.appendChild(h);
      const ul = document.createElement("ul");
      for (const m of d.members) {
        const li = document.createElement("li");
        li.textContent = memberName(m) + (m.isAdmin ? " (admin)" : "");
        ul.appendChild(li);
      }
      body.appendChild(ul);
    }
  } catch (e) {
    body.textContent = "Details unavailable";
  }
}

export function closeDetails() {
  const panel = el("details-panel");
  if (panel) panel.classList.add("hidden");
}

export function bindDetails() {
  const heading = el("peer-heading");
  if (heading) {
    heading.addEventListener("click", () => {
      if (state.selectedChat) openDetails(state.selectedChat);
    });
  }
  const close = el("details-close");
  if (close) close.addEventListener("click", closeDetails);
}
