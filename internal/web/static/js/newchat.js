import { api, el, setResult } from "./api.js";

function contactName(c) {
  return c.nickName || c.name ||
    (c.profile ? (c.profile.givenName + " " + c.profile.familyName).trim() : "") ||
    c.number || c.uuid || "Unknown";
}

export function bindNewChat(selectChat) {
  const btn = el("new-chat-btn");
  const panel = el("new-chat-panel");
  const search = el("new-chat-search");
  const list = el("new-chat-list");
  const lookupBtn = el("new-chat-lookup");
  const result = el("new-chat-result");
  if (!btn || !panel || !search || !list) return;
  let contacts = [];

  async function loadContacts() {
    try { contacts = await (await api("/api/contacts")).json(); } catch (e) { contacts = []; }
    renderList();
  }
  function renderList() {
    list.innerHTML = "";
    const q = search.value.toLowerCase();
    for (const c of contacts) {
      const hay = (contactName(c) + " " + (c.number || "") + " " + (c.uuid || "")).toLowerCase();
      if (q && !hay.includes(q)) continue;
      const li = document.createElement("li");
      li.setAttribute("role", "button");
      li.tabIndex = 0;
      li.textContent = contactName(c) + (c.number ? " — " + c.number : "");
      li.addEventListener("click", () => {
        if (c.uuid) selectChat(c.uuid);
      });
      list.appendChild(li);
    }
  }
  btn.addEventListener("click", () => {
    panel.classList.toggle("hidden");
    if (!panel.classList.contains("hidden")) loadContacts();
  });
  const createBtn = el("create-group-btn");
  if (createBtn) {
    createBtn.addEventListener("click", async () => {
      const name = window.prompt("Group name");
      if (!name || !name.trim()) return;
      const memberInput = window.prompt("Member UUIDs, comma-separated (use the contact list above)");
      const members = (memberInput || "").split(",").map((s) => s.trim()).filter(Boolean);
      if (!members.length) return;
      try {
        const data = await (await api("/api/group", { method: "POST", body: JSON.stringify({ action: "create", name: name.trim(), members }) })).json();
        if (data.chat_id) selectChat(data.chat_id);
      } catch (err) {
        setResult("new-chat-result", "Error: " + err.message, false);
      }
    });
  }
  search.addEventListener("input", renderList);
  if (lookupBtn) {
    lookupBtn.addEventListener("click", async () => {
      const number = search.value.trim();
      if (!/^\+[1-9]\d{7,14}$/.test(number)) {
        setResult("new-chat-result", "Enter a valid E.164 number", false);
        return;
      }
      try {
        const st = await (await api("/api/user-status?number=" + encodeURIComponent(number))).json();
        if (st.isRegistered && st.uuid) {
          selectChat(st.uuid);
        } else {
          setResult("new-chat-result", number + " is not on Signal", false);
        }
      } catch (err) {
        setResult("new-chat-result", "Error: " + err.message, false);
      }
    });
  }
}
