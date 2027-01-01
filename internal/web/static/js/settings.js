import { state, setting } from "./state.js";
import { api } from "./api.js";
import { h, dialog, toast } from "./dom.js";
import { showSetup, describeConnection } from "./setup.js";

export const notificationsOn = () => setting("notifications") === "1" && "Notification" in window && Notification.permission === "granted";

export async function openSettings() {
  const theme = h("select", { onchange: () => {
    setting("theme", theme.value);
    window.applyTheme();
  } }, [["auto", "Same as the system"], ["light", "Light"], ["dark", "Dark"]].map(([value, label]) =>
    h("option", { value, selected: (setting("theme") || "auto") === value }, label)));

  const notify = h("input", { type: "checkbox", checked: notificationsOn(), onchange: async () => {
    setting("notifications", notify.checked ? "1" : "0");
    if (notify.checked && "Notification" in window) await Notification.requestPermission();
    if (notify.checked && !notificationsOn()) {
      notify.checked = false;
      setting("notifications", "0");
      toast("The browser does not allow notifications for this page.");
    }
  } });

  const devices = h("ul", null, h("li", null, "Loading…"));
  api("/api/devices").then((list) => {
    devices.replaceChildren(...(list || []).map((d) => h("li", null, (d.name || "Phone") + (d.lastSeenTimestamp ? " — last seen " + new Date(d.lastSeenTimestamp).toLocaleDateString() : ""))));
  }, (e) => devices.replaceChildren(h("li", null, "Not available: " + e.message)));

  const answer = await dialog("Settings", h("div", { class: "settings" },
    h("label", null, "Theme", theme),
    h("label", null, "Notifications for new messages", notify),
    h("h3", null, "Account"),
    h("p", null, state.status.account || "None"),
    h("p", null, describeConnection()),
    h("h3", null, "Linked devices"), devices,
    h("p", null, "If this device was removed on the phone, link it again. Messages stored here stay."),
    h("button", { class: "btn", type: "submit", value: "link" }, "Link again…"),
  ), [], { cancel: "Done" });
  if (answer === "link") showSetup(true);
}
