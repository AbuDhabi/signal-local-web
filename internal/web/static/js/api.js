import { toast } from "./dom.js";

const TOKEN = window.__SIGNAL_TOKEN || ""; // set by operator if web_token is set in settings.json; empty otherwise

// api calls the server: GET without a body, otherwise POST with JSON or
// a FormData. It throws for every answer that is not a success; the
// error carries the decoded answer in `data`.
export async function api(path, body) {
  const headers = {};
  if (TOKEN) headers.Authorization = "Bearer " + TOKEN;
  const options = { headers };
  if (body instanceof FormData) {
    Object.assign(options, { method: "POST", body });
  } else if (body !== undefined) {
    headers["Content-Type"] = "application/json";
    Object.assign(options, { method: "POST", body: JSON.stringify(body) });
  }
  let res;
  try {
    res = await fetch(path, options);
  } catch (e) {
    throw new Error("the local server does not answer");
  }
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    const error = new Error(data.error || res.statusText || "error " + res.status);
    error.data = data;
    throw error;
  }
  return data;
}

// attempt is for what the user started: a failure is shown on screen.
// Returns the answer, or undefined when it failed.
export async function attempt(what, path, body) {
  try {
    return await api(path, body);
  } catch (e) {
    toast(what + ": " + e.message);
    return undefined;
  }
}

// merged returns a function that runs fn, but never twice at a time.
// Calls during a run lead to one more run after it.
export function merged(fn) {
  let running = null;
  let again = false;
  return () => {
    again = true;
    running = running || (async () => {
      try {
        while (again) {
          again = false;
          await fn();
        }
      } finally {
        running = null;
      }
    })();
    return running;
  };
}

export const chatQuery = (chatID) => "chat_id=" + encodeURIComponent(chatID);
