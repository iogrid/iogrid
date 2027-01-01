import type { Line, Month } from "./lines";

const NANO = 1_000_000_000n;

/** The whole number, as a spreadsheet reads it: "-1.5". Nothing is rounded in the books. */
function exact(nano: bigint): string {
  const less = nano < 0n;
  const n = less ? -nano : nano;
  const rest = String(n % NANO).padStart(9, "0").replace(/0+$/, "");
  return `${less ? "-" : ""}${n / NANO}${rest && `.${rest}`}`;
}

/** A name that begins as a formula does is only a name: no program may reckon with it. */
function cell(text: string): string {
  const plain = /^[=+\-@\t\r]/.test(text) ? `'${text}` : text;
  return /[",\r\n]/.test(plain) ? `"${plain.replaceAll('"', '""')}"` : plain;
}

const two = (n: number) => String(n).padStart(2, "0");

function row(l: Line): string {
  const at = new Date(l.at);
  const day = `${at.getFullYear()}-${two(at.getMonth() + 1)}-${two(at.getDate())}`;
  // Of what is counted by days there is no minute.
  const time = l.kind === "earned" || l.kind === "storage" ? "" : `${two(at.getHours())}:${two(at.getMinutes())}`;
  return [
    day,
    time,
    cell(l.title),
    cell(l.more ?? ""),
    exact(l.amount),
    l.then === null ? "" : exact(l.then),
    l.paid?.price === undefined ? "" : (l.paid.price / 100).toFixed(2),
    l.paid?.price === undefined ? "" : l.paid.currency.toUpperCase(),
    l.paid?.id ?? "",
  ].join(",");
}

const HEAD = "Day,Time,What,About,GRID,GRID afterwards,Paid,Currency,Order";

/** What is open now is in the month's sums, so it is in its table too, and says that it is not all of it. */
const soFar = (l: Line): Line => (l.kind === "run" ? { ...l, more: `${l.more ?? ""} It goes on, so this is not all of it yet.`.trim() } : l);

/** A month as a table for the books (RFC 4180): every line, also those that the page has not shown yet. */
export const table = (month: Month): string => [HEAD, ...month.lines.map(soFar).map(row), ""].join("\r\n");

/** Gives him a file with a text. */
export function give(name: string, type: string, text: string): void {
  const url = URL.createObjectURL(new Blob([text], { type: `${type};charset=utf-8` }));
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  a.click();
  // Not at once: some browsers read it only after the click is over.
  setTimeout(() => URL.revokeObjectURL(url), 10_000);
}

/** The table as a file. The mark in front tells a spreadsheet that names may have any letter. */
export const save = (month: Month) => give(`iogrid-${month.name.toLowerCase().replaceAll(" ", "-")}.csv`, "text/csv", `\uFEFF${table(month)}`);
