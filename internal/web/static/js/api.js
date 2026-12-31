const TOKEN = window.__SIGNAL_TOKEN || ""; // set by operator if web_token is set in settings.json; empty otherwise

export function api(path, opts) {
  const headers = { "Content-Type": "application/json" };
  if (TOKEN) headers.Authorization = "Bearer " + TOKEN;
  return fetch(path, { headers, ...(opts || {}) });
}

export function el(id) { return document.getElementById(id); }

export function setResult(id, text, ok) {
  const node = el(id);
  if (!node) return;
  node.textContent = text;
  node.style.color = ok ? "" : "var(--danger)";
}

export async function postJSON(path, body) {
  const res = await api(path, { method: "POST", body: JSON.stringify(body) });
  let data = {};
  try { data = await res.json(); } catch (e) { /* non-JSON */ }
  if (!res.ok) throw new Error(data.error || res.statusText);
  return data;
}

export async function getJSON(path) {
  const res = await api(path);
  if (!res.ok) throw new Error(res.statusText);
  return res.json();
}
