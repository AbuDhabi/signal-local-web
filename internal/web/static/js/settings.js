import { state } from "./state.js";
import { api, el } from "./api.js";

export function applyTheme(theme) {
  document.body.dataset.theme = theme || "auto";
  try { localStorage.setItem("theme", theme || "auto"); } catch (e) { /* no storage */ }
}

export async function openSettings() {
  const panel = el("settings-panel");
  if (!panel) return;
  panel.classList.remove("hidden");
  const list = el("devices-list");
  list.innerHTML = "";
  try {
    const devices = await (await api("/api/devices")).json();
    for (const d of devices) {
      const li = document.createElement("li");
      li.textContent = (d.name || "Device") + " (id " + d.id + ")";
      list.appendChild(li);
    }
  } catch (e) {
    list.textContent = "Devices unavailable";
  }
  const themeSel = el("theme-select");
  if (themeSel) {
    let saved = "auto";
    try { saved = localStorage.getItem("theme") || "auto"; } catch (e) { /* no storage */ }
    themeSel.value = saved;
    applyTheme(saved);
  }
  const notif = el("notifications-toggle");
  if (notif) notif.checked = state.notificationsEnabled;
}

export function bindSettings() {
  const btn = el("settings-btn");
  if (btn) btn.addEventListener("click", openSettings);
  const close = el("settings-close");
  if (close) close.addEventListener("click", () => el("settings-panel").classList.add("hidden"));
  const themeSel = el("theme-select");
  if (themeSel) themeSel.addEventListener("change", () => applyTheme(themeSel.value));
  const notif = el("notifications-toggle");
  if (notif) {
    notif.addEventListener("change", async () => {
      if (notif.checked) {
        if ("Notification" in window && Notification.permission === "granted") {
          state.notificationsEnabled = true;
        } else if ("Notification" in window) {
          try { state.notificationsEnabled = (await Notification.requestPermission()) === "granted"; } catch (e) { state.notificationsEnabled = false; }
        }
        if (state.notificationsEnabled) {
          try { localStorage.setItem("notifications", "1"); } catch (e) { /* no storage */ }
        }
      } else {
        state.notificationsEnabled = false;
        try { localStorage.setItem("notifications", "0"); } catch (e) { /* no storage */ }
      }
      notif.checked = state.notificationsEnabled;
      const btn = el("notifications-btn");
      if (btn) {
        btn.textContent = state.notificationsEnabled ? "Notifications on" : "Enable notifications";
        btn.setAttribute("aria-pressed", String(state.notificationsEnabled));
      }
    });
  }
}
