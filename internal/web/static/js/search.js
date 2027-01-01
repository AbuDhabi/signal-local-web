import { state } from "./state.js";
import { api, el } from "./api.js";
import { loadMessages } from "./messages.js";

export function bindSearch(selectChat) {
  const input = el("global-search");
  const results = el("search-results");
  if (!input || !results) return;
  let timer = null;
  input.addEventListener("input", () => {
    if (timer) clearTimeout(timer);
    timer = setTimeout(async () => {
      const q = input.value.trim();
      results.innerHTML = "";
      if (!q) return;
      try {
        const hits = await (await api("/api/search?q=" + encodeURIComponent(q))).json();
        for (const hit of hits.slice(0, 20)) {
          const li = document.createElement("li");
          li.setAttribute("role", "button");
          li.tabIndex = 0;
          li.textContent = hit.text;
          li.addEventListener("click", async () => {
            state.selectedChat = hit.chat_id;
            await selectChat(hit.chat_id);
            await loadMessages({ target: hit.timestamp });
          });
          results.appendChild(li);
        }
      } catch (e) { /* search is best-effort */ }
    }, 300);
  });
}
