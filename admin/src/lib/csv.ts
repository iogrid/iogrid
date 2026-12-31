export type Cell = string | number | undefined | null;

/** A program for tables runs a cell that begins like this as a formula, and some of what stands here others have typed. */
const FORMULA = /^[=+\-@\t\r]/;

function cell(value: Cell): string {
  const s = typeof value === "string" && FORMULA.test(value) ? `'${value}` : String(value ?? "");
  return /[",\r\n]/.test(s) ? `"${s.replace(/"/g, '""')}"` : s;
}

/** A table as a file (RFC 4180). The first sign says that it is UTF-8: without it Excel reads "ü" wrongly. */
export const csv = (rows: Cell[][]) => `\uFEFF${rows.map((row) => `${row.map(cell).join(",")}\r\n`).join("")}`;

export function save(name: string, text: string, type = "text/csv") {
  const url = URL.createObjectURL(new Blob([text], { type: `${type};charset=utf-8` }));
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  a.click();
  setTimeout(() => URL.revokeObjectURL(url), 60_000);
}
