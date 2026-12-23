#!/usr/bin/env node
// test-web-from-files.mjs — starts the built server of web or admin as its image
// does, with every secret in a file, and signs a person in: with a real Postgres
// that takes the login only over TLS and with a password, and a small mail
// server that checks the login too.
//
// Usage: node scripts/test-web-from-files.mjs web|admin
//   needs `pnpm build` in that folder, and a THROWAWAY Postgres server: PGHOST,
//   PGPORT, PGUSER and PGPASSWORD default to localhost, 5432, postgres and
//   postgres. It changes the settings of that server and changes them back.

import { spawn, spawnSync } from "node:child_process";
import { randomBytes } from "node:crypto";
import { cpSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import net from "node:net";
import { tmpdir } from "node:os";
import path from "node:path";
import { setTimeout as sleep } from "node:timers/promises";
import { fileURLToPath } from "node:url";

const app = process.argv[2];
if (app !== "web" && app !== "admin") {
  console.error("usage: test-web-from-files.mjs web|admin");
  process.exit(2);
}
const root = path.join(path.dirname(fileURLToPath(import.meta.url)), "..");
const dir = path.join(root, app);
const postgres = createRequire(path.join(dir, "package.json"))("postgres");
const tmp = mkdtempSync(path.join(tmpdir(), "from-files-"));
const cleanups = [() => rmSync(tmp, { recursive: true })];
let failed = 0;

function check(what, ok, detail = "") {
  console.log(`${ok ? "ok   " : "FAIL "} ${what}${ok || !detail ? "" : `: ${detail}`}`);
  if (!ok) failed++;
}

async function eventually(what, fn) {
  for (const end = Date.now() + 60_000; Date.now() < end; await sleep(200)) {
    const v = await fn();
    if (v) return v;
  }
  throw new Error(`waited 60 s for ${what}`);
}

// The marks are what the output of the server must not have in it.
const marks = {};
function secret(name, before = "", after = "") {
  marks[name] = randomBytes(12).toString("hex");
  return before + marks[name] + after;
}
const nasty = (name) => secret(name, "p@:/?#%41 ", " &=+,;'\"\\$");
const file = (name, value) => {
  const p = path.join(tmp, name);
  mkdirSync(path.dirname(p), { recursive: true });
  writeFileSync(p, value, { mode: 0o600 });
  return p;
};
const quote = (s) => `'${s.replaceAll("'", "''")}'`;

// ── Postgres: TLS and a password for this login ──────────────────────────────
async function database() {
  // A certificate is made for a name, not for 127.0.0.1.
  const host = (process.env.PGHOST ?? "localhost").replace(/^127\.0\.0\.1$/, "localhost");
  const port = process.env.PGPORT ?? "5432";
  const admin = postgres({
    host,
    port: Number(port),
    username: process.env.PGUSER ?? "postgres",
    password: process.env.PGPASSWORD ?? "postgres",
    database: "postgres",
    max: 1,
    onnotice: () => {},
  });
  cleanups.unshift(() => admin.end());
  const run = (sql) => admin.unsafe(sql);
  const shell = (cmd) => run(`COPY (SELECT 1 WHERE false) TO PROGRAM ${quote(cmd)}`);
  const put = (name, text) =>
    run(
      `COPY (SELECT unnest(string_to_array(${quote(text.trimEnd())}, E'\\n'))) TO PROGRAM ${quote(`umask 077 && cat > ${name}`)}`,
    );

  const openssl = (...args) => {
    const r = spawnSync("openssl", args, { cwd: tmp, encoding: "utf8" });
    if (r.status !== 0) throw new Error(`openssl ${args[0]}: ${r.stderr}`);
  };
  file("san.cnf", `subjectAltName=DNS:${host}\n`);
  openssl("req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1", "-subj", "/CN=from-files test CA", "-keyout", "ca.key", "-out", "ca.crt");
  openssl("req", "-newkey", "rsa:2048", "-nodes", "-subj", `/CN=${host}`, "-keyout", "srv.key", "-out", "srv.csr");
  openssl("x509", "-req", "-days", "1", "-in", "srv.csr", "-CA", "ca.crt", "-CAkey", "ca.key", "-CAcreateserial", "-extfile", "san.cnf", "-out", "srv.crt");
  await put("from-files.crt", readFileSync(path.join(tmp, "srv.crt"), "utf8"));
  await put("from-files.key", readFileSync(path.join(tmp, "srv.key"), "utf8"));

  const [{ hba_file: hba }] = await run("SHOW hba_file");
  await shell(`cp "${hba}" from-files.hba`);
  await put("from-files.rules", 'hostssl all "/^from_files_" all scram-sha-256\nhost all "/^from_files_" all reject');
  await shell(`cat from-files.rules from-files.hba > "${hba}"`);
  cleanups.unshift(async () => {
    await shell(`cat from-files.hba > "${hba}" && rm from-files.*`);
    for (const s of ["ssl", "ssl_cert_file", "ssl_key_file"]) await run(`ALTER SYSTEM RESET ${s}`);
    await run("SELECT pg_reload_conf()");
  });
  await run("ALTER SYSTEM SET ssl_cert_file = 'from-files.crt'");
  await run("ALTER SYSTEM SET ssl_key_file = 'from-files.key'");
  await run("ALTER SYSTEM SET ssl = on");
  await run("SELECT pg_reload_conf()");
  await eventually("Postgres to turn TLS on", async () => (await run("SHOW ssl"))[0].ssl === "on");

  const name = `from_files_${app}`;
  const parts = { host, port, database: `${name}/db`, username: `${name}@role`, password: nasty("the database password"), sslmode: "verify-full", "ca.crt": readFileSync(path.join(tmp, "ca.crt"), "utf8") };
  const role = `"${parts.username}"`;
  const db = `"${parts.database}"`;
  await run(`DROP DATABASE IF EXISTS ${db} WITH (FORCE)`);
  await run(`DROP ROLE IF EXISTS ${role}`);
  await run(`CREATE ROLE ${role} LOGIN PASSWORD ${quote(parts.password)}`);
  await run(`CREATE DATABASE ${db} OWNER ${role}`);
  cleanups.unshift(async () => {
    await run(`DROP DATABASE ${db} WITH (FORCE)`);
    await run(`DROP ROLE ${role}`);
  });
  for (const [k, v] of Object.entries(parts)) file(`db/${k}`, `${v}\n`);

  const owner = postgres({ ...parts, port: Number(port), ssl: { ca: parts["ca.crt"] }, max: 1, onnotice: () => {} });
  await owner.unsafe(readFileSync(path.join(root, "web/drizzle/migrations/0000_init.sql"), "utf8"));
  await owner.end();
  return {
    dir: path.join(tmp, "db"),
    tls: async () =>
      (
        await run(
          `SELECT count(*)::int AS n FROM pg_stat_activity JOIN pg_stat_ssl USING (pid) WHERE usename = ${quote(parts.username)} AND ssl`,
        )
      )[0].n > 0,
    async changePassword() {
      const next = nasty("the next database password");
      await run(`ALTER ROLE ${role} PASSWORD ${quote(next)}`);
      file("db/password", `${next}\n`);
      await run(`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE usename = ${quote(parts.username)}`);
    },
  };
}

// ── Mail: takes a message only after the right login ─────────────────────────
async function mailServer(user, password) {
  const mails = [];
  const server = net.createServer((c) => {
    let mode = "command";
    let text = "";
    let buffer = "";
    c.on("error", () => {});
    c.write("220 test\r\n");
    c.on("data", (d) => {
      buffer += d;
      for (let i; (i = buffer.indexOf("\r\n")) >= 0; ) {
        const line = buffer.slice(0, i);
        buffer = buffer.slice(i + 2);
        if (mode === "data") {
          if (line !== ".") {
            text += `${line}\n`;
            continue;
          }
          mails.push(text.replace(/=\n/g, "").replace(/=3D/g, "="));
          mode = "in";
          c.write("250 taken\r\n");
        } else if (/^EHLO/i.test(line)) c.write("250-test\r\n250 AUTH PLAIN\r\n");
        else if (/^AUTH PLAIN /i.test(line)) {
          const login = Buffer.from(line.slice(11), "base64").toString();
          mode = login === `\0${user}\0${password}` ? "in" : mode;
          c.write(mode === "in" ? "235 welcome\r\n" : "535 wrong login\r\n");
        } else if (/^QUIT/i.test(line)) c.end("221 bye\r\n");
        else if (mode !== "in") c.write("530 log in first\r\n");
        else if (/^DATA/i.test(line)) {
          mode = "data";
          text = "";
          c.write("354 go on\r\n");
        } else c.write("250 ok\r\n");
      }
    });
  });
  await new Promise((r) => server.listen(0, "127.0.0.1", r));
  cleanups.unshift(() => server.close());
  return { port: server.address().port, mails };
}

// ── The server, laid out and started as in the image ─────────────────────────
cpSync(path.join(dir, ".next/standalone"), path.join(tmp, "app"), { recursive: true, verbatimSymlinks: true });
// Built inside the workspace, the app is one folder deeper than in the image.
const site = [path.join(tmp, "app"), path.join(tmp, "app", app)].find((p) => existsSync(path.join(p, "server.js")));
cpSync(path.join(dir, ".next/static"), path.join(site, ".next/static"), { recursive: true });
cpSync(path.join(dir, "settings-from-files.cjs"), path.join(site, "settings-from-files.cjs"));
const command = JSON.parse(readFileSync(path.join(dir, "Dockerfile"), "utf8").match(/^CMD (\[.*\])$/m)[1]);

function start(env) {
  const p = spawn(process.execPath, command.slice(1), { cwd: site, env: { NODE_ENV: "production", HOSTNAME: "127.0.0.1", ...env } });
  const s = { out: "", code: undefined, stop: () => p.kill("SIGKILL") };
  p.stdout.on("data", (d) => (s.out += d));
  p.stderr.on("data", (d) => (s.out += d));
  p.on("exit", (code) => (s.code = code ?? -1));
  cleanups.unshift(s.stop);
  return s;
}
const quiet = (s) => Object.entries(marks).filter(([, m]) => s.out.includes(m)).map(([name]) => name);

async function freePort() {
  const s = net.createServer();
  await new Promise((r) => s.listen(0, "127.0.0.1", r));
  const { port } = s.address();
  await new Promise((r) => s.close(r));
  return port;
}

async function main() {
  const db = await database();
  const mailPassword = nasty("the mail password");
  const mail = await mailServer("sender", mailPassword);
  const port = await freePort();
  const base = `http://127.0.0.1:${port}`;
  const s = start({
    PORT: String(port),
    AUTH_URL: base,
    AUTH_TRUST_HOST: "true",
    IOGRID_ADMIN_EMAILS: "person@example.org",
    IOGRID_ADMIN_HOST: "localhost",
    EMAIL_FROM: "no-reply@example.org",
    DATABASE_BINDING_DIR: db.dir,
    AUTH_SECRET_FILE: file("auth", `${secret("AUTH_SECRET")}\n`),
    IOGRID_SERVICE_TOKEN_FILE: file("token", secret("IOGRID_SERVICE_TOKEN")),
    GOOGLE_CLIENT_SECRET_FILE: file("google", secret("GOOGLE_CLIENT_SECRET")),
    EMAIL_SERVER_HOST_FILE: file("mail-host", "127.0.0.1\n"),
    EMAIL_SERVER_PORT_FILE: file("mail-port", `${mail.port}\n`),
    EMAIL_SERVER_USER_FILE: file("mail-user", "sender\n"),
    EMAIL_SERVER_PASSWORD_FILE: file("mail-password", `${mailPassword}\n`),
  });
  await eventually("the server", async () => {
    if (s.code !== undefined) throw new Error(`the server ended with ${s.code}:\n${s.out}`);
    return fetch(`${base}/healthz`).then((r) => r.ok, () => false);
  });

  // Signs in by e-mail as a browser does; returns the cookies.
  async function signIn() {
    const jar = new Map();
    const go = async (url, init = {}) => {
      const r = await fetch(url.replace(/^https?:\/\/[^/]+/, base), {
        redirect: "manual",
        ...init,
        headers: { ...init.headers, cookie: [...jar].map(([k, v]) => `${k}=${v}`).join("; ") },
      });
      for (const c of r.headers.getSetCookie()) {
        const [, k, v] = c.match(/^([^=]+)=([^;]*)/);
        jar.set(k, v);
      }
      return r;
    };
    const { csrfToken } = await (await go(`${base}/api/auth/csrf`)).json();
    const before = mail.mails.length;
    const asked = await go(`${base}/api/auth/signin/nodemailer`, {
      method: "POST",
      headers: { "content-type": "application/x-www-form-urlencoded" },
      body: new URLSearchParams({ csrfToken, email: "person@example.org", callbackUrl: base }),
    });
    const sent = mail.mails.length > before;
    const link = sent && mail.mails.at(-1).match(/https?:\/\/\S+\/api\/auth\/callback\/nodemailer\?[^\s"<>]+/);
    if (!link) return { go, problem: `no mail; answer ${asked.status} to ${asked.headers.get("location")}` };
    const back = await go(link[0].replaceAll("&amp;", "&"));
    const session = await (await go(`${base}/api/auth/session`)).json();
    return { go, session, problem: `callback ${back.status} to ${back.headers.get("location")}` };
  }

  const page = app === "web" ? "/provider" : "/providers";
  const anonymous = await fetch(base + page, { redirect: "manual" });
  check(`${page} needs a sign-in`, anonymous.status === 307, `${anonymous.status}`);
  const first = await signIn();
  check("a person signs in by e-mail", first.session?.user?.email === "person@example.org", first.problem);
  check("the server uses Postgres with this login over TLS", await db.tls());
  // The middleware runs in the edge runtime, which has its own process.env.
  const inside = await first.go(base + page);
  check(`${page} opens with the session`, inside.status === 200, `${inside.status} ${inside.headers.get("location")}`);

  await db.changePassword();
  await sleep(500);
  const second = await signIn();
  check("a sign-in works after a new database password", second.session?.user?.email === "person@example.org", second.problem);

  s.stop();
  check("no secret in the output", quiet(s).length === 0, quiet(s).join(", "));
  check("there is output", s.out.includes("Ready"), s.out);

  const twice = start({ AUTH_SECRET: secret("a plain secret"), AUTH_SECRET_FILE: file("twice", "x") });
  await eventually("the refusal", () => twice.code !== undefined);
  check("refuses a secret that is set twice", twice.code === 1 && twice.out.includes("AUTH_SECRET and AUTH_SECRET_FILE are both set"), twice.out);
  check("names no value then", quiet(twice).length === 0);

  // The second address is a valid URL, with a part of the password as the host.
  for (const [what, before] of [["cannot be parsed", ""], ["is misread", "x@"]]) {
    const badPort = await freePort();
    const password = `${before}${secret(`half a password (${what})`)}/${secret(`the other half (${what})`)}`;
    const bad = start({ PORT: String(badPort), AUTH_URL: base, AUTH_SECRET: "x", DATABASE_URL: `postgres://user:${password}@localhost:1/x` });
    await eventually("the server", () => fetch(`http://127.0.0.1:${badPort}/healthz`).then((r) => r.ok, () => false));
    await fetch(`http://127.0.0.1:${badPort}/api/auth/session`);
    await eventually("a line about the address", () => bad.out.includes("DATABASE_URL is not a valid address"));
    check(`an address that ${what} is not in the output`, quiet(bad).length === 0, quiet(bad).join(", "));
  }
}

try {
  await main();
} catch (err) {
  check("the test ran to its end", false, err.stack);
}
for (const c of cleanups) await c();
process.exit(failed ? 1 : 0);
