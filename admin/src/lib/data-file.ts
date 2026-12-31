/** What gateway-bff gathers about one person (its handlers/data_requests.go): each part is one table of one service. */
export interface DataFile {
  person: string;
  made_at: string;
  parts: { from: string; name: string; what: string; rows: Record<string, unknown>[]; of: number }[];
  /** Sentences about what is kept and does not stand here, and why. */
  not: string[];
}

const SIGNS: Record<string, string> = { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" };
/** Others have typed much of what stands in the file: in the page it is text and nothing else. */
const text = (s: string) => s.replace(/[&<>"']/g, (sign) => SIGNS[sign]!);

const TIME = /^\d{4}-\d\d-\d\d[T ]\d\d:\d\d:\d\d/;
const time = (at: string) => `${new Date(at).toLocaleString("en-GB", { dateStyle: "medium", timeStyle: "short", timeZone: "UTC" })} UTC`;

function value(of: unknown): string {
  if (of === null || of === undefined || of === "") return "–";
  if (typeof of === "boolean") return of ? "yes" : "no";
  if (typeof of === "string" && TIME.test(of) && Number.isFinite(Date.parse(of))) return time(of);
  return typeof of === "object" ? JSON.stringify(of) : String(of);
}

const nothing = (of: unknown) => value(of) === "–";
const inWords = (column: string) => column.replace(/_/g, " ");
const lines = (n: number) => `${n.toLocaleString("en-US")} ${n === 1 ? "line" : "lines"}`;

function table(rows: DataFile["parts"][number]["rows"]): string {
  const columns = [...new Set(rows.flatMap((row) => Object.keys(row)))].filter((c) => rows.some((row) => !nothing(row[c])));
  const head = columns.map((c) => `<th scope="col">${text(inWords(c))}</th>`).join("");
  const body = rows.map((row) => `<tr>${columns.map((c) => `<td>${text(value(row[c]))}</td>`).join("")}</tr>`).join("\n");
  return `<div class="t" tabindex="0"><table><thead><tr>${head}</tr></thead><tbody>\n${body}\n</tbody></table></div>`;
}

const LOOK = `body{font:16px/1.5 system-ui,sans-serif;color:#14181f;max-width:1100px;margin:0 auto;padding:24px 16px}
h1{font-size:28px;line-height:1.2}h2{font-size:19px;margin:36px 0 6px}p{margin:6px 0}.soft{color:#55606e}
.t{overflow-x:auto;border:1px solid #d5dbe3;border-radius:8px;margin-top:8px}table{border-collapse:collapse;font-size:14px}
th,td{text-align:left;vertical-align:top;padding:6px 12px;border-bottom:1px solid #e6eaef;max-width:420px;overflow-wrap:anywhere}
th{white-space:nowrap;background:#f4f6f9}tr:last-child td{border-bottom:0}@media print{.t{overflow:visible}}`;

/** The file as one page to read, which needs nothing from anywhere and shows itself in every browser. */
export function dataPage(file: DataFile): string {
  const [there, none] = [file.parts.filter((p) => p.rows.length), file.parts.filter((p) => !p.rows.length)];
  return `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'">
<title>What ioGrid keeps about you</title>
<style>${LOOK}</style>
</head>
<body>
<h1>What ioGrid keeps about you</h1>
<p class="soft">Made on ${text(time(file.made_at))}. Your number with us is ${text(file.person)}. Why we keep each thing, and for how long, stands on iogrid.org/privacy.</p>
${there
  .map((p) => {
    const some = p.of > p.rows.length ? `The newest ${p.rows.length.toLocaleString("en-US")} of ${lines(p.of)}.` : `${lines(p.rows.length)}.`;
    return `<h2>${text(p.what)}</h2>\n<p class="soft">${some}</p>\n${table(p.rows)}`;
  })
  .join("\n")}
${none.length ? `<h2>Where there is nothing about you</h2>\n<ul>${none.map((p) => `<li>${text(p.what)}</li>`).join("")}</ul>` : ""}
${file.not.length ? `<h2>What does not stand here</h2>\n<ul>${file.not.map((s) => `<li>${text(s)}</li>`).join("")}</ul>` : ""}
</body>
</html>
`;
}
