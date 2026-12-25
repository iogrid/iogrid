#!/usr/bin/env node
// test-request-size.mjs — starts the built server of web or admin as its image
// does and sends a request with a large body to every route file, every page and
// a few addresses without one: each answers 413 above the size and hands on what
// is within it (request-size.cjs). The files are looked for, so a new route is
// asked as well. Then a body that does not arrive: 408 after 20 seconds.
//
// Usage: node scripts/test-request-size.mjs web|admin
//   needs `pnpm install` and `pnpm build` in that folder. No database.

import { mkdtempSync, readdirSync, readFileSync, rmSync } from "node:fs";
import http from "node:http";
import { createRequire } from "node:module";
import { tmpdir } from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

import { layOut, ready, startServer } from "./built-app.mjs";
import { freePort, onFreePorts } from "./free-port.mjs";

const app = process.argv[2];
if (app !== "web" && app !== "admin") {
  console.error("usage: test-request-size.mjs web|admin");
  process.exit(2);
}
const dir = path.join(path.dirname(fileURLToPath(import.meta.url)), "..", app);
const larger = createRequire(import.meta.url)(path.join(dir, "larger-bodies.cjs"));
const SIZE = 64 << 10;
const tmp = mkdtempSync(path.join(tmpdir(), "request-size-"));
let failed = 0;

function check(what, ok, detail = "") {
  if (!ok) failed++;
  console.log(`${ok ? "ok   " : "FAIL "} ${what}${ok || !detail ? "" : `: ${detail}`}`);
}

// ── What the app answers to ──────────────────────────────────────────────────
const METHODS = ["GET", "POST", "PUT", "PATCH", "DELETE"];
const src = path.join(dir, "src");
const addresses = [];
for (const file of readdirSync(src, { recursive: true }).map(String).sort()) {
  const [, folder, kind] = file.match(/^(?:app|pages)(\/.*)?\/(route|page|[\w[\].-]+)\.[cm]?[jt]sx?$/) ?? [];
  if (!kind || (file.startsWith("app/") && !["route", "page"].includes(kind))) continue;
  if (file.startsWith("pages/")) throw new Error(`src/${file}: this test does not know the folder src/pages yet`);
  const url = (folder ?? "")
    .split("/")
    .filter((part) => !/^\(.*\)$|^@/.test(part)) // in no address
    .map((part) => (part.startsWith("[...") || part.startsWith("[[...") ? "signin/google" : part.startsWith("[") ? "7" : part))
    .join("/") || "/";
  const source = readFileSync(path.join(src, file), "utf8");
  const methods = kind === "page" ? ["POST"] : METHODS.filter((m) => new RegExp(`^export (?:async function|function|const) (?:${m}\\b|\\{[^}]*\\b${m}\\b)`, "m").test(source));
  if (methods.length === 0) throw new Error(`src/${file}: this test finds no method in it`);
  addresses.push({ url, methods, file, kind });
}
const routes = addresses.filter((a) => a.kind === "route").length;
const others = [
  "/api/auth",
  "/api/auth/",
  "/api/auth/callback/nodemailer",
  "/api/auth/callback/google?code=x",
  "/api/auth/signin/nodemailer/more/",
  "/api/auth/signout",
  "/api/auth/no/such/thing",
  "/api/a-route-of-tomorrow",
  "/no/such/page",
  "/_next/image?url=x&w=64&q=75",
  "/_next/static/none.js",
  "/favicon.ico",
  "//api/auth/signin/google",
  "/API/AUTH/SIGNIN/GOOGLE",
  "/api/auth/%73ignin/google",
  ...Object.keys(larger).flatMap((name) => [`${name.split(" ")[1]}/`, name.split(" ")[1].toUpperCase()]),
];
for (const url of others) addresses.push({ url, methods: [], file: "", kind: "other" });

// ── One request ──────────────────────────────────────────────────────────────
/** Sends `size` bytes that are fit for a JSON route, with their length or in chunks. */
function send(base, method, url, { size, stated = true, headers = {}, ends = true, says = size }) {
  return new Promise((resolve) => {
    const begin = Date.now();
    const req = http.request(new URL(base).origin, {
      method,
      path: url,
      agent: false,
      signal: AbortSignal.timeout(40_000), // an answer comes after 20 seconds at the latest
      headers: {
        "content-type": "application/json",
        ...headers,
        ...(stated ? { "content-length": says } : { "transfer-encoding": "chunked" }),
      },
    });
    let answer;
    const done = (v) => resolve({ ms: Date.now() - begin, body: "", headers: {}, ...v });
    req.on("error", (err) => answer || done({ status: err.code ?? err.message }));
    req.on("response", (res) => {
      answer = res;
      let body = "";
      res.on("data", (d) => (body += d));
      res.on("close", () => done({ status: res.statusCode, headers: res.headers, body }));
    });
    const text = `{"a":"${"x".repeat(Math.max(0, size - 8))}"}`;
    if (ends) req.end(text);
    else req.write(text);
  });
}

const code = (r) => {
  try {
    return JSON.parse(r.body).code;
  } catch {
    return r.body.slice(0, 80);
  }
};

// ── The test ─────────────────────────────────────────────────────────────────
try {
  const built = layOut(dir, path.join(tmp, app));
  const { s, base } = await onFreePorts(async () => {
    const port = await freePort();
    const base = `http://localhost:${port}`;
    const s = startServer(built, {
      PORT: String(port),
      AUTH_URL: base,
      AUTH_TRUST_HOST: "true",
      AUTH_SECRET: "only-for-this-test",
    });
    try {
      await ready(s, `${base}/healthz`);
    } catch (err) {
      s.stop();
      throw err;
    }
    return { s, base };
  });
  try {
    const late = Promise.all(
      [
        ["half of a form", "/api/auth/signin/google", { says: 100, size: 50, ends: false }],
        ["chunks without an end", "/api/auth/callback/nodemailer", { stated: false, size: 50, ends: false }],
        ["half of a server action", "/account", { says: 100, size: 50, ends: false, headers: { "next-action": "0".repeat(42) } }],
        ["a form for no page", "/no/such/page", { says: 100, size: 50, ends: false, headers: { accept: "text/html" } }],
        ...Object.keys(larger).map((name) => [`half of ${name}`, name.split(" ")[1], { says: SIZE * 2, size: SIZE, ends: false }]),
      ].map(async ([what, url, opts]) => [what, opts.headers, await send(base, "POST", url, opts)]),
    );

    for (const { url, methods, file, kind } of addresses) {
      const wrong = [];
      for (const method of METHODS) {
        const most = larger[`${method} ${url}`] ?? SIZE;
        for (const stated of [true, false]) {
          const r = await send(base, method, url, { size: most + 1, stated });
          if (r.status !== 413 || code(r) !== "too_large" || r.headers["cache-control"] !== "no-store") {
            wrong.push(`${method} ${most + 1} bytes ${stated ? "with their length" : "in chunks"}: ${r.status} ${code(r)}`);
          }
          if (!methods.includes(method)) continue;
          const within = await send(base, method, url, { size: most, stated });
          if (typeof within.status !== "number" || [408, 413, 503].includes(within.status) && ["too_large", "late_body", "busy"].includes(code(within))) {
            wrong.push(`${method} ${most} bytes ${stated ? "with their length" : "in chunks"}: ${within.status} ${code(within)}`);
          }
        }
      }
      check(`${url}${file && ` (${kind}, ${methods.join(" ")})`}`, wrong.length === 0, wrong.join("; "));
    }
    check(`${routes} route files and ${addresses.length - routes - others.length} pages were asked`, routes > 0 && addresses.length > routes + others.length, "none was found");

    // In the form that whoever sent it can show.
    for (const [who, headers] of [
      ["a browser with a form", { accept: "text/html,*/*;q=0.8", "content-type": "application/x-www-form-urlencoded" }],
      ["a browser with a file", { accept: "text/html,*/*;q=0.8", "content-type": "multipart/form-data; boundary=x" }],
      ["a server action", { accept: "text/x-component", "content-type": "text/plain;charset=UTF-8", "next-action": "0".repeat(42) }],
    ]) {
      const r = await send(base, "POST", "/account", { size: SIZE + 1, headers });
      check(`${who} gets plain words`, r.status === 413 && r.body === "the body of the request is larger than 64 KB" && r.headers["content-type"].startsWith("text/plain"), `${r.status} ${r.headers["content-type"]} ${r.body.slice(0, 80)}`);
    }
    const head = await send(base, "HEAD", "/api/auth/session", { size: SIZE + 1 });
    check("a HEAD with a large body", head.status === 413 && head.body === "", `${head.status} ${head.body}`);
    const large = await send(base, "POST", "/api/auth/signin/google", { size: 20 << 20 });
    check("20 MB get their answer while they are sent", large.status === 413 && code(large) === "too_large", `${large.status} ${code(large)}`);

    for (const [what, headers, r] of await late) {
      const words = headers ? r.body : JSON.parse(r.body || "{}").message;
      check(`${what}: 408 after 20 s`, r.status === 408 && words === "the body of the request did not arrive in time" && r.ms > 19_000 && r.ms < 30_000, `${r.status} ${r.body.slice(0, 80)} after ${r.ms} ms`);
    }
    const page = await fetch(`${base}/account`);
    check("the sign-in page is there afterwards", page.status === 200, `${page.status}`);
    if (failed) console.log(s.out.split("\n").slice(-30).join("\n"));
  } finally {
    s.stop();
  }
} finally {
  rmSync(tmp, { recursive: true, force: true });
}
console.log(failed ? `${failed} failed` : "all passed");
process.exit(failed ? 1 : 0);
