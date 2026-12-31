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
