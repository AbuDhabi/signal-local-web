import { state } from "./state.js";
import { api, attempt } from "./api.js";
import { el, h, iconButton } from "./dom.js";

let wanted = false; // opened through "Link again"

export async function loadStatus() {
  try {
    state.status = await api("/api/status");
    connected(true);
  } catch (e) {
    connected(false);
  }
}

// describeConnection says in words how things are with signal-cli.
export function describeConnection() {
  const s = state.status;
  if (s.signalCliAvailable) return "Connected to signal-cli at " + s.signalCliDaemon;
  const detail = s.daemonDetail ? ": " + s.daemonDetail : "";
  return "Not connected to signal-cli (" + (s.daemonState || "unknown") + ")" + detail;
}

// connected updates the banner and the setup screen. server is whether
// our own server answers.
export function connected(server) {
  const s = state.status;
  const banner = el("banner");
  let text = "";
  if (!server) text = "The local server does not answer, trying again…";
  else if (s.account && !s.signalCliAvailable) {
    text = s.daemonState === "starting" ? "Starting Signal…"
      : s.daemonState === "failed" ? "Signal is not running: " + s.daemonDetail
        : "Disconnected, trying again…";
  }
  banner.hidden = !text;
  banner.textContent = text;
  banner.title = text && server ? s.daemonDetail || "" : "";
  if (server) {
    el("setup").hidden = Boolean(s.account) && !wanted;
    el("layout").hidden = !el("setup").hidden;
    el("setup-close").hidden = !s.account;
  }
}

export function showSetup(show) {
  wanted = show;
  if (!show && linking) api("/api/link/cancel", {}).catch(() => {});
  el("link-qr").replaceChildren();
  el("link-result").textContent = "";
  connected(true);
}

let linking = false;

async function link(button) {
  const qr = el("link-qr");
  const say = (text) => { el("link-result").textContent = text; };
  button.disabled = linking = true;
  say("Asking signal-cli for a code…");
  const started = await attempt("Could not start linking", "/api/link", { name: el("link-name").value.trim() || "web" });
  if (!started) say("");
  while (started && linking) {
    if (!qr.firstChild) {
      qr.replaceChildren(...[
        started.qr && h("img", { alt: "QR code to scan with your phone", src: URL.createObjectURL(new Blob([started.qr], { type: "image/svg+xml" })) }),
        h("details", null, h("summary", null, "The code as text"), h("code", null, started.uri)),
      ].filter(Boolean));
      say("Scan this with your phone: Signal → Settings → Linked devices → Link new device.");
    }
    await new Promise((resolve) => setTimeout(resolve, 1000));
    const st = await api("/api/link/status").catch(() => ({ state: "linking" }));
    if (st.state === "linking") continue;
    qr.replaceChildren();
    linking = false;
    if (st.state === "linked") {
      say("");
      wanted = false;
      await loadStatus();
    } else if (!el("setup").hidden) {
      say("Not linked: " + (st.detail || "please try again") + ".");
    }
  }
  button.disabled = linking = false;
}

export function bindSetup() {
  el("setup-close").append(iconButton("close", "Close", () => showSetup(false)));
  el("link-form").addEventListener("submit", (e) => {
    e.preventDefault();
    link(e.submitter);
  });
  // submitTo sends one of the two forms for a new number.
  const submitTo = (form, path, body, done) => form.addEventListener("submit", async (e) => {
    e.preventDefault();
    e.submitter.disabled = true;
    if (await attempt("That did not work", path, body())) done();
    e.submitter.disabled = false;
  });
  submitTo(el("register-form"), "/api/register", () => ({
    number: el("register-number").value.trim(),
    captcha: el("register-captcha").value.trim(),
  }), () => {
    el("register-result").textContent = "Signal sends you a code. Enter it below.";
    el("verify-pin").focus();
  });
  submitTo(el("verify-form"), "/api/verify", () => ({ pin: el("verify-pin").value.trim() }), () => {
    wanted = false;
    loadStatus();
  });
}
