// Small helpers for building the page. Message content only ever gets
// into it as text nodes, never as HTML.

export const el = (id) => document.getElementById(id);

// h creates an element: h("button", {class: "x", onclick: f}, "text", node).
export function h(tag, props, ...children) {
  const node = document.createElement(tag);
  if (tag === "button") node.type = "button";
  for (const [name, value] of Object.entries(props || {})) {
    if (value === undefined || value === null || value === false) continue;
    if (name === "class") node.className = value;
    else if (name.startsWith("on")) node.addEventListener(name.slice(2), value);
    else node.setAttribute(name, value === true ? "" : value);
  }
  node.append(...children.flat().filter((c) => c !== undefined && c !== null && c !== false));
  return node;
}

// Icons are outlines in a 24 by 24 square.
const ICONS = {
  compose: "M4 20h4L19 9l-4-4L4 16v4zM13.5 6.5l4 4",
  more: "M12 5.5v.01M12 12v.01M12 18.5v.01",
  back: "M15 5l-7 7 7 7",
  close: "M6 6l12 12M18 6L6 18",
  search: "M11 18a7 7 0 1 0 0-14 7 7 0 0 0 0 14zM16 16l5 5",
  attach: "M20 11l-8.5 8.5a5 5 0 0 1-7-7L13 4a3.5 3.5 0 0 1 5 5l-8.5 8.5a2 2 0 0 1-3-3L14 7",
  send: "M12 20V5M5.5 11.5L12 5l6.5 6.5",
  check: "M5 12.5l5 5L19.5 7",
  react: "M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18zM8.5 14a4 4 0 0 0 7 0M9 9.5v.01M15 9.5v.01",
  reply: "M10 6l-6 6 6 6M4 12h9a7 7 0 0 1 7 7",
  edit: "M4 20h4L19 9l-4-4L4 16v4z",
  trash: "M5 7h14M10 7V4h4v3M7 7l1 13h8l1-13",
  muted: "M6 16V11a6 6 0 0 1 9-5M18 11v5l1.5 2H8M10.5 21h3M4 4l16 16",
  pinned: "M9 4h6l-1 6 3 3H7l3-3-1-6zM12 13v7",
  timer: "M12 21a8 8 0 1 0 0-16 8 8 0 0 0 0 16zM12 9v4l2.5 2M9.5 2h5",
  down: "M5 9l7 7 7-7",
  file: "M6 3h8l4 4v14H6zM14 3v4h4",
  group: "M9 11a3.5 3.5 0 1 0 0-7 3.5 3.5 0 0 0 0 7zM2.5 20a6.5 6.5 0 0 1 13 0M16 4.5a3.5 3.5 0 0 1 0 6.5M18 14a6.5 6.5 0 0 1 3.5 6",
  call: "M6 3h3l2 5-2.5 1.5a11 11 0 0 0 6 6L16 13l5 2v3a3 3 0 0 1-3 3A15 15 0 0 1 3 6a3 3 0 0 1 3-3z",
  sending: "M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18zM12 7v5l3 2",
  sent: "M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18zM8 12.5l3 3L16 9.5",
  delivered: "M1.5 12.5l4.5 4.5L15 7M11 15l2 2L22.5 7",
  failed: "M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18zM12 7.5v5.5M12 16.5v.01",
};

const SVG = "http://www.w3.org/2000/svg";

// icon draws one of ICONS; with a label it means something by itself.
export function icon(name, label) {
  const svg = document.createElementNS(SVG, "svg");
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("class", "icon icon-" + name);
  if (label) {
    svg.setAttribute("role", "img");
    svg.setAttribute("aria-label", label);
    const title = document.createElementNS(SVG, "title");
    title.textContent = label;
    svg.append(title);
  } else {
    svg.setAttribute("aria-hidden", "true");
  }
  const path = document.createElementNS(SVG, "path");
  path.setAttribute("d", ICONS[name]);
  svg.append(path);
  return svg;
}

export function iconButton(name, label, onclick, extraClass) {
  return h("button", { class: "icon-btn " + (extraClass || ""), "aria-label": label, title: label, onclick }, icon(name));
}

// reconcile makes the children of container match items without touching
// what stays the same: playing media, focus and selection survive.
// An item is {key, sig, make, update}: make() creates the node, again
// when sig changed; update(node) runs every time.
export function reconcile(container, items) {
  const old = container.reconciled || new Map();
  const next = new Map();
  const focused = container.contains(document.activeElement) ? document.activeElement : null;
  let refocus = focused;
  for (const item of items) {
    let entry = old.get(item.key);
    if (!entry || entry.sig !== item.sig) {
      const node = item.make();
      if (entry) {
        if (entry.node.contains(focused)) {
          // Move the focus to the same control in the new node.
          const controls = (n) => [n, ...n.querySelectorAll("button, a, input")];
          refocus = controls(node)[controls(entry.node).indexOf(focused)];
        }
        entry.node.replaceWith(node);
      }
      entry = { sig: item.sig, node };
    }
    if (item.update) item.update(entry.node);
    next.set(item.key, entry);
  }
  for (const [key, entry] of old) if (!next.has(key)) entry.node.remove();
  let at = container.firstChild;
  for (const { node } of next.values()) {
    if (node === at) at = at.nextSibling;
    else container.insertBefore(node, at);
  }
  container.reconciled = next;
  if (refocus && refocus.isConnected && refocus !== document.activeElement) refocus.focus({ preventScroll: true });
}

// toast shows a short message for a few seconds, above everything else.
export function toast(text) {
  const box = el("toast");
  box.textContent = text;
  if (box.matches(":popover-open")) box.hidePopover();
  box.showPopover();
  clearTimeout(box.timer);
  box.timer = setTimeout(() => box.hidePopover(), 6000);
}

// popup shows content next to an element. The browser closes it on
// Escape and on a click elsewhere.
export function popup(anchor, content, label) {
  const box = h("div", { class: "popup", popover: "auto", "aria-label": label }, content);
  document.body.append(box);
  box.addEventListener("toggle", (e) => {
    if (e.newState === "closed") box.remove();
  });
  box.showPopover();
  const a = anchor.getBoundingClientRect();
  const b = box.getBoundingClientRect();
  const below = a.bottom + b.height + 8 < innerHeight;
  box.style.top = Math.max(8, below ? a.bottom + 4 : a.top - b.height - 4) + "px";
  box.style.left = Math.max(8, Math.min(a.left, innerWidth - b.width - 8)) + "px";
  const first = box.querySelector("button, input");
  if (first) first.focus();
  return box;
}

// menu shows a popup with one button per entry: [label, action] or
// [label, action, "danger"]. Empty entries are skipped.
export function menu(anchor, label, entries) {
  const buttons = entries.filter(Boolean).map(([text, action, kind]) => h("button", {
    class: "menu-item " + (kind || ""),
    role: "menuitem",
    onclick: () => {
      box.hidePopover();
      anchor.focus();
      action();
    },
  }, text));
  const list = h("div", { role: "menu", "aria-label": label }, buttons);
  list.addEventListener("keydown", (e) => {
    const step = { ArrowDown: 1, ArrowUp: -1 }[e.key];
    if (!step) return;
    e.preventDefault();
    const i = buttons.indexOf(document.activeElement);
    buttons[(i + step + buttons.length) % buttons.length].focus();
  });
  const box = popup(anchor, list, label);
}

// dialog asks something and resolves to the value of the button pressed,
// or null for Cancel and Escape. buttons: [[label, value, kind], …].
// With `check`, a button only closes the dialog when check(value) says so.
export function dialog(title, content, buttons, { check, cancel = "Cancel" } = {}) {
  return new Promise((resolve) => {
    const heading = h("h2", null, title);
    const form = h("form", { method: "dialog" }, heading, content, h("div", { class: "dialog-buttons" },
      h("button", { class: "btn", onclick: () => box.close("") }, cancel),
      buttons.map(([label, value, kind]) => h("button", { class: "btn " + (kind || ""), type: "submit", value }, label))));
    const box = h("dialog", { "aria-label": title }, form);
    form.addEventListener("submit", (e) => {
      if (check && !check(e.submitter.value)) e.preventDefault();
    });
    box.addEventListener("close", () => {
      box.remove();
      resolve(box.returnValue || null);
    });
    document.body.append(box);
    box.showModal();
  });
}

// --- avatars ---

const withoutPicture = new Set();
const newPictures = new Map(); // id -> how many new pictures there were
let pictureVersion = 0;

// forgetPictures has all avatars asked for again when next drawn.
export function forgetPictures() {
  withoutPicture.clear();
  pictureVersion++;
}

export function initials(name) {
  const words = name.match(/[\p{L}\p{N}]+/gu) || [];
  return (words.length > 1 ? [...words[0]][0] + [...words[words.length - 1]][0] : [...(words[0] || "?")][0]).toUpperCase();
}

const hue = (id) => [...id].reduce((sum, c) => (sum * 31 + c.charCodeAt(0)) >>> 0, 0) % 360;
export const colour = (id) => "hsl(" + hue(id) + " 45% 42%)";

// avatar shows initials and, when there is one, the picture over them.
export function avatar(id, name, large) {
  const node = h("span", { class: "avatar" + (large ? " large" : ""), "data-avatar": id, "aria-hidden": "true" }, initials(name));
  node.style.background = colour(id);
  if (!withoutPicture.has(id)) addPicture(node, id);
  return node;
}

// The version is there because the browser may still have an old picture.
const pictureURL = (id) => "/api/avatar?chat_id=" + encodeURIComponent(id) + "&v=" + pictureVersion + "." + (newPictures.get(id) || 0);

function addPicture(node, id) {
  const src = pictureURL(id);
  node.append(h("img", {
    alt: "",
    src,
    onerror: (e) => { // also for "no picture (yet)"
      if (src === pictureURL(id)) withoutPicture.add(id);
      e.target.remove();
    },
  }));
}

// newPicture puts a chat's new picture wherever it is on screen.
export function newPicture(id) {
  withoutPicture.delete(id);
  newPictures.set(id, (newPictures.get(id) || 0) + 1);
  for (const node of document.querySelectorAll('.avatar[data-avatar="' + CSS.escape(id) + '"]')) {
    node.querySelector("img")?.remove();
    addPicture(node, id);
  }
}

// avatarKey changes when an avatar has to be drawn again.
export const avatarKey = (id, name) => id + "|" + name + "|" + pictureVersion;
