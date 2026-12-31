"use strict";

const TOKEN = window.__SIGNAL_TOKEN || ""; // set by operator if web_token is set in settings.json; empty otherwise
let selectedPeer = null;

function api(path, opts) {
  const headers = { "Content-Type": "application/json" };
  if (TOKEN) headers.Authorization = "Bearer " + TOKEN;
  return fetch(path, { headers, ...(opts || {}) });
}

function el(id) { return document.getElementById(id); }

function setResult(id, text, ok) {
  const node = el(id);
  node.textContent = text;
  node.style.color = ok ? "" : "#b00000";
}

function renderStatus(status) {
  const node = el("status");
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
}

async function loadStatus() {
  try {
    renderStatus(await (await api("/api/status")).json());
  } catch (e) {
    el("status").textContent = "Status unavailable";
  }
}

async function loadConversations() {
  const list = el("conversations");
  list.innerHTML = "";
  let convs = [];
  try { convs = await (await api("/api/conversations")).json(); } catch (e) { return; }
  for (const c of convs) {
    const li = document.createElement("li");
    li.className = c.peer === selectedPeer ? "selected" : "";
    const title = document.createElement("strong");
    title.textContent = c.peer;
    const meta = document.createElement("span");
    meta.className = "meta";
    meta.textContent = c.last_text ? " — " + c.last_text : "";
    li.append(title, meta);
    li.addEventListener("click", () => selectPeer(c.peer));
    list.appendChild(li);
  }
}

function selectPeer(peer) {
  selectedPeer = peer;
  el("peer-heading").textContent = peer;
  loadConversations();
  loadMessages();
}

async function loadMessages() {
  if (!selectedPeer) return;
  const list = el("messages");
  list.innerHTML = "";
  let msgs = [];
  try { msgs = await (await api("/api/messages?recipient=" + encodeURIComponent(selectedPeer))).json(); } catch (e) { return; }
  for (const m of msgs) {
    const li = document.createElement("li");
    li.className = m.direction === "outgoing" ? "outgoing" : "incoming";
    const body = document.createElement("span");
    body.textContent = m.text;
    const meta = document.createElement("span");
    meta.className = "meta";
    meta.textContent = m.timestamp ? " " + new Date(m.timestamp).toLocaleString() : "";
    li.append(body, meta);
    list.appendChild(li);
  }
}

async function submitJSON(formId, resultId, path, body) {
  try {
    const res = await api(path, { method: "POST", body: JSON.stringify(body) });
    const data = await res.json();
    if (!res.ok) throw new Error(data.error || res.statusText);
    setResult(resultId, "Done: " + (data.status || "ok"), true);
    return true;
  } catch (e) {
    setResult(resultId, "Error: " + e.message, false);
    return false;
  }
}

el("refresh").addEventListener("click", () => { loadStatus(); loadConversations(); loadMessages(); });
el("register-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  await submitJSON("register-form", "setup-result", "/api/register", { number: el("register-number").value.trim() });
});
el("verify-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  await submitJSON("verify-form", "setup-result", "/api/verify", { pin: el("verify-pin").value.trim() });
});
el("new-form").addEventListener("submit", (e) => {
  e.preventDefault();
  const peer = el("new-peer").value.trim();
  if (/^\+[1-9]\d{7,14}$/.test(peer)) selectPeer(peer);
  else setResult("send-result", "Enter a valid E.164 number", false);
});
el("send-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  if (!selectedPeer) { setResult("send-result", "Select a conversation first", false); return; }
  const ok = await submitJSON("send-form", "send-result", "/api/send", { recipient: selectedPeer, text: el("send-text").value.trim() });
  if (ok) { el("send-text").value = ""; loadMessages(); loadConversations(); }
});

try {
  const events = new EventSource("/api/events");
  events.addEventListener("message", () => { loadConversations(); loadMessages(); });
} catch (e) { /* polling fallback: refresh button */ }

loadStatus();
loadConversations();
