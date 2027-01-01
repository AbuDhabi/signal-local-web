// Checks static/js/text.js. Run by TestPageText when node is installed.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const source = readFileSync(new URL("../static/js/text.js", import.meta.url), "utf8");
const { links, pieces, plainText, listTime, dayName, duration } = await import("data:text/javascript," + encodeURIComponent(source));

// draw shows pieces as [text:STYLES:link] to compare them.
const draw = (text, styles, mentions) => pieces(text, styles, mentions, (m) => m.name)
  .map((p) => [p.text, [...p.styles].sort().join("+"), p.link].filter(Boolean).join(":")).join("|");
const range = (style, start, length) => ({ style, start, length });

assert.equal(draw("plain"), "plain");
assert.equal(draw(""), "");
// Overlapping styles, whatever their case.
assert.equal(draw("abcdef", [range("BOLD", 0, 4), range("italic", 2, 4)]), "ab:BOLD|cd:BOLD+ITALIC|ef:ITALIC");
// Offsets count UTF-16 units: the emoji is two.
assert.equal(draw("😀 bold", [range("BOLD", 3, 4)]), "😀 |bold:BOLD");
assert.equal(draw("hi \uFFFC!", [range("BOLD", 0, 5)], [{ name: "Bob", start: 3, length: 1 }]), "hi :BOLD|@Bob:BOLD+MENTION|!:BOLD");
// A style that starts inside a link, and ranges past the end.
assert.equal(draw("see https://a.example/x now", [range("BOLD", 12, 99)]), "see |https://:https://a.example/x|a.example/x:BOLD:https://a.example/x| now:BOLD");
assert.equal(draw("ab", [range("BOLD", 5, 2), range("BOLD", 1, 0)], [{ name: "x", start: 1, length: 9 }]), "ab");
const hidden = pieces("a secret b", [range("SPOILER", 2, 6), range("BOLD", 4, 1)], [], String);
assert.deepEqual(hidden.map((p) => p.spoiler), [undefined, 0, 0, 0, undefined]);

const urls = (text) => links(text).map((l) => l.url);
assert.deepEqual(urls("(see https://en.example/a_(b)), http://x.example/?q=1."), ["https://en.example/a_(b)", "http://x.example/?q=1"]);
assert.deepEqual(urls("javascript:alert(1) data:text/html,x"), []);
assert.equal(plainText({ text: "\uFFFC and \uFFFC", mentions: [{ name: "A", start: 0, length: 1 }, { name: "B", start: 6, length: 1 }] }, (m) => m.name), "@A and @B");

const now = new Date(2026, 4, 20, 15, 0).getTime(); // a Wednesday
const ago = (minutes) => now - minutes * 60000;
assert.equal(listTime(ago(0), now), "now");
assert.equal(listTime(now + 5000, now), "now");
assert.equal(listTime(ago(59), now), "59m");
assert.match(listTime(ago(120), now), /^1\D?00|^13\D00/); // the clock, not the weekday
const weekday = (ts) => new Date(ts).toLocaleString(undefined, { weekday: "short" });
assert.equal(listTime(ago(24 * 60), now), weekday(ago(24 * 60)));
assert.match(listTime(ago(8 * 24 * 60), now), /12/);
assert.match(listTime(ago(400 * 24 * 60), now), /2025/);
assert.equal(dayName(ago(14 * 60), now), "Today");
assert.equal(dayName(ago(16 * 60), now), "Yesterday");
assert.doesNotMatch(dayName(ago(5 * 24 * 60), now), /2026/);
assert.match(dayName(ago(400 * 24 * 60), now), /2025/);
assert.deepEqual([0, 30, 3600, 604800 * 4, 5400].map(duration), ["off", "30 seconds", "1 hour", "4 weeks", "90 minutes"]);
