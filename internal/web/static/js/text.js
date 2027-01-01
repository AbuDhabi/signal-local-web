// Message text and times. Nothing here touches the rest of the page, so
// text_test.mjs can check it with node.

const LINK = /https?:\/\/[^\s<>"\uFFFC]+/gi;

// links finds web addresses, without the punctuation that follows them.
export function links(text) {
  const found = [];
  for (const match of text.matchAll(LINK)) {
    let url = match[0].replace(/[.,;:!?'*_~]+$/, "");
    while (url.endsWith(")") && url.split(")").length > url.split("(").length) url = url.slice(0, -1).replace(/[.,;:!?]+$/, "");
    found.push({ start: match.index, end: match.index + url.length, url });
  }
  return found;
}

const ranges = (list) => (list || []).filter((r) => r.length > 0 && r.start >= 0)
  .map((r) => ({ ...r, end: r.start + r.length }));

// pieces cuts a text at every place where a style, mention or link
// starts or ends. Offsets count UTF-16 units, like JavaScript strings.
// Returns [{text, styles: Set, link, spoiler}]; spoiler is a number that
// pieces of the same hidden passage share.
export function pieces(text, styles, mentions, nameOf) {
  const style = ranges(styles);
  const mention = ranges(mentions).filter((m) => m.end <= text.length);
  const link = links(text);
  const cuts = new Set([0, text.length]);
  for (const r of [...style, ...mention, ...link]) {
    cuts.add(Math.min(r.start, text.length));
    cuts.add(Math.min(r.end, text.length));
  }
  const at = [...cuts].sort((a, b) => a - b);
  const out = [];
  for (let i = 0; i + 1 < at.length; i++) {
    const inside = (r) => r.start <= at[i] && at[i] < r.end;
    const piece = { text: text.slice(at[i], at[i + 1]), styles: new Set() };
    for (const r of style.filter(inside)) piece.styles.add(String(r.style).toUpperCase());
    const hidden = style.findIndex((r) => inside(r) && String(r.style).toUpperCase() === "SPOILER");
    if (hidden >= 0) piece.spoiler = hidden;
    const named = mention.find(inside);
    if (named) {
      if (named.start !== at[i]) continue; // the name stands for all of it
      piece.text = "@" + nameOf(named);
      piece.styles.add("MENTION");
    }
    const linked = link.find(inside);
    if (linked) piece.link = linked.url;
    out.push(piece);
  }
  return out;
}

// plainText is a message's text with names for the mentions.
export const plainText = (m, nameOf) => pieces(m.text || "", [], m.mentions, nameOf).map((p) => p.text).join("");

const DAY = 24 * 60 * 60 * 1000;
const startOfDay = (ts) => new Date(ts).setHours(0, 0, 0, 0);

// format writes a time in the browser's language. The formatters are
// kept: making one takes far longer than using it.
const formatters = new Map();
function format(ts, options) {
  const key = JSON.stringify(options);
  if (!formatters.has(key)) formatters.set(key, new Intl.DateTimeFormat(undefined, options));
  return formatters.get(key).format(ts);
}

const sameYear = (a, b) => new Date(a).getFullYear() === new Date(b).getFullYear();

export const clock = (ts) => format(ts, { hour: "numeric", minute: "2-digit" });
export const fullTime = (ts) => format(ts, { dateStyle: "full", timeStyle: "short" });

// listTime is the short form for the chat list.
export function listTime(ts, now = Date.now()) {
  const minutes = Math.floor((now - ts) / 60000);
  if (minutes < 1) return "now";
  if (minutes < 60) return minutes + "m";
  if (startOfDay(ts) === startOfDay(now)) return clock(ts);
  if (now - ts < 6 * DAY) return format(ts, { weekday: "short" });
  return format(ts, { day: "numeric", month: "short", year: sameYear(ts, now) ? undefined : "numeric" });
}

// dayName is the heading above a day's messages.
export function dayName(ts, now = Date.now()) {
  const days = Math.round((startOfDay(now) - startOfDay(ts)) / DAY);
  if (days === 0) return "Today";
  if (days === 1) return "Yesterday";
  return format(ts, { weekday: "short", day: "numeric", month: "short", year: sameYear(ts, now) ? undefined : "numeric" });
}

export function duration(seconds) {
  for (const [size, name] of [[604800, "week"], [86400, "day"], [3600, "hour"], [60, "minute"], [1, "second"]]) {
    const n = seconds / size;
    if (Number.isInteger(n) && n > 0) return n + " " + name + (n === 1 ? "" : "s");
  }
  return "off";
}
