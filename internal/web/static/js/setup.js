import { api, el, postJSON, setResult } from "./api.js";

export function renderStatus(status) {
  const node = el("status");
  if (!node) return;
  if (!status.account) {
    node.textContent = "No account configured — set \"account\" in ~/.signal/settings.json";
  } else if (status.signalCliAvailable) {
    node.textContent = "Account: " + status.account + " · daemon: up (" + status.signalCliDaemon + ")";
  } else {
    node.textContent = "Account: " + status.account + " · daemon: NOT UP (" + status.signalCliDaemon + ")"
      + (status.daemonState ? " — " + status.daemonState : "")
      + (status.daemonDetail ? ": " + status.daemonDetail.split("\n")[0] : "");
  }
  node.classList.toggle("warn", !status.signalCliAvailable || !status.account);
  el("setup").classList.toggle("hidden", Boolean(status.account && status.signalCliAvailable));
  const banner = el("banner");
  if (banner) {
    banner.hidden = Boolean(status.account && status.signalCliAvailable);
    if (banner.hidden === false) banner.textContent = "Daemon disconnected — messages may not arrive until it recovers.";
  }
}

export async function loadStatus() {
  try {
    renderStatus(await (await api("/api/status")).json());
  } catch (e) {
    const node = el("status");
    if (node) node.textContent = "Status unavailable";
  }
}

async function pollLinkStatus() {
  const deadline = Date.now() + 180000;
  while (Date.now() < deadline) {
    try {
      const st = await (await api("/api/link/status")).json();
      if (st.state === "linked") {
        setResult("link-status", "Linked as " + st.account + " — the chat list should appear automatically.", true);
        return;
      }
      if (st.state !== "linking") {
        setResult("link-status", "Link failed: " + (st.detail || st.state), false);
        return;
      }
      setResult("link-status", "Waiting for scan…", true);
    } catch (e) { /* keep polling */ }
    await new Promise((r) => setTimeout(r, 2000));
  }
  setResult("link-status", "Link timed out — try again.", false);
}

export function bindSetup() {
  const linkForm = el("link-form");
  if (linkForm) {
    linkForm.addEventListener("submit", async (e) => {
      e.preventDefault();
      el("link-uri").textContent = "";
      el("link-qr").innerHTML = "";
      try {
        const data = await postJSON("/api/link", { name: el("link-name").value.trim() || "web" });
        // Server-generated SVG (built only from the QR module grid).
        if (data.qr) el("link-qr").innerHTML = data.qr;
        el("link-uri").textContent = "Scan the QR code (or this URI) with the Signal app on your phone: " + data.uri;
        pollLinkStatus();
      } catch (err) {
        setResult("link-status", "Error: " + err.message, false);
      }
    });
  }
  const registerForm = el("register-form");
  if (registerForm) {
    registerForm.addEventListener("submit", async (e) => {
      e.preventDefault();
      try {
        await postJSON("/api/register", {
          number: el("register-number").value.trim(),
          captcha: el("register-captcha").value.trim(),
        });
        setResult("setup-result", "Done: registered", true);
      } catch (err) {
        setResult("setup-result", "Error: " + err.message, false);
      }
    });
  }
  const verifyForm = el("verify-form");
  if (verifyForm) {
    verifyForm.addEventListener("submit", async (e) => {
      e.preventDefault();
      try {
        await postJSON("/api/verify", { pin: el("verify-pin").value.trim() });
        setResult("setup-result", "Done: verified", true);
      } catch (err) {
        setResult("setup-result", "Error: " + err.message, false);
      }
    });
  }
}
