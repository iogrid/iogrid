/** Numbers and times as people say them. */

const NUMBERS = ["No", "One", "Two", "Three", "Four", "Five", "Six", "Seven", "Eight", "Nine", "Ten", "Eleven", "Twelve"];

/** The first word of a sentence: "Four", "17". */
export const numberWord = (n: number) => NUMBERS[n] ?? n.toLocaleString("en-US");

/** "1 Mac", "3 Macs", "1,200 people". */
export const count = (n: number, one: string, more = `${one}s`) => `${n.toLocaleString("en-US")} ${n === 1 ? one : more}`;

/** Makes a sentence of what somebody has written, which may have its end already. */
export const sentence = (text: string) => (/[.!?…]\s*$/.test(text) ? text.trimEnd() : `${text}.`);

const STEPS: [seconds: number, below: number, name: string][] = [
  [1, 60, "second"],
  [60, 60, "minute"],
  [3_600, 48, "hour"],
  [86_400, 60, "day"],
];

/** "just now", "20 seconds ago", "3 hours ago"; after two months the day. */
export function ago(iso: string | number | undefined, now = Date.now()): string {
  const then = typeof iso === "number" ? iso : Date.parse(iso ?? "");
  if (!Number.isFinite(then)) return "never";
  const seconds = Math.max(0, Math.round((now - then) / 1000));
  if (seconds < 5) return "just now";
  for (const [step, below, name] of STEPS) {
    const n = Math.floor(seconds / step);
    if (n < below) return `${count(n, name)} ago`;
  }
  return `on ${day(then)}`;
}

const day = (at: number) => new Date(at).toLocaleDateString("en-GB", { dateStyle: "medium" });

/** "27 Dec 2026, 14:02", by the clock of the device. */
export function when(iso: string | number | undefined): string {
  const at = typeof iso === "number" ? iso : Date.parse(iso ?? "");
  return Number.isFinite(at) ? new Date(at).toLocaleString("en-GB", { dateStyle: "medium", timeStyle: "short" }) : "never";
}
