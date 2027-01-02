#!/usr/bin/env node
// test-web-from-files.mjs — starts the built server of web or admin as its image
// does, with every secret in a file, and signs a person in: with a real, empty
// Postgres that takes the login only over TLS and with a password, and a small
// mail server that checks the login too. Then the same with an address of the
// database that has an sslmode in it, with and without TLS on the server. And when
// /readyz says yes: with, without and before its database, after it was there, when
// it only reads, and when the first connections to it are dead.
// identity-svc is a stand-in here; web/tests/journey has the real one.
//
// Usage: node scripts/test-web-from-files.mjs web|admin
//   needs `pnpm install` and `pnpm build` in that folder, and
//   a THROWAWAY Postgres server: PGHOST, PGPORT, PGUSER and PGPASSWORD default to
//   localhost, 5432, postgres and postgres. It changes the settings of that
//   server and changes them back.

import { execFile, spawnSync } from "node:child_process";
import { randomBytes } from "node:crypto";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import net from "node:net";
import { tmpdir } from "node:os";
import path from "node:path";
import { setTimeout as sleep } from "node:timers/promises";
import { fileURLToPath } from "node:url";

import { eventually, layOut, newBrowser, ready, startIdentity, startMailServer, startServer } from "./built-app.mjs";
import { freePort, onFreePorts } from "./free-port.mjs";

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
  // The mail server of this test has the same certificate.
  file("san.cnf", `subjectAltName=DNS:${host},IP:127.0.0.1\n`);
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
  const tlsIs = (want) => eventually(`Postgres to turn TLS ${want}`, async () => (await run("SHOW ssl"))[0].ssl === want);
  await tlsIs("on");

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

  // A role without the right to make anything. The rules above say nothing
  // about it, so the server takes it with and without TLS.
  const guest = `guest_${app}`;
  const guestPassword = secret("the password in the address");
  await run(`DROP DATABASE IF EXISTS ${guest} WITH (FORCE)`);
  await run(`DROP ROLE IF EXISTS ${guest}`);
  await run(`CREATE ROLE ${guest} LOGIN PASSWORD ${quote(guestPassword)}`);
  cleanups.unshift(async () => {
    await run(`DROP DATABASE IF EXISTS ${guest} WITH (FORCE)`);
    await run(`DROP ROLE ${guest}`);
  });

  // Whether the open connections of a role are encrypted.
  const encrypted = async (user) =>
    (
      await run(
        `SELECT ssl FROM pg_stat_activity JOIN pg_stat_ssl USING (pid) WHERE usename = ${quote(user)}`,
      )
    ).map((r) => r.ssl);
  const inside = async (fn, name = guest) => {
    const sql = postgres({ host, port: Number(port), username: process.env.PGUSER ?? "postgres", password: process.env.PGPASSWORD ?? "postgres", database: name, max: 1, onnotice: () => {} });
    try {
      return await fn(sql);
    } finally {
      await sql.end();
    }
  };
  const tables = (name) =>
    inside(async (sql) => (await sql`SELECT tablename FROM pg_tables WHERE schemaname = 'public' ORDER BY 1`).map((r) => r.tablename).join(), name);
  return {
    dir: path.join(tmp, "db"),
    encrypted: () => encrypted(parts.username),
    tables: () => tables(parts.database),
    guest: {
      address: (query, at = `${host}:${port}`) => `postgres://${guest}:${guestPassword}@${at}/${guest}?${query}`,
      connect: () => net.connect(Number(port), host),
      ca: path.join(tmp, "ca.crt"),
      encrypted: () => encrypted(guest),
      drop: () => run(`DROP DATABASE IF EXISTS ${guest} WITH (FORCE)`),
      onlyReads: (yes) => run(`ALTER ROLE ${guest} ${yes ? "SET default_transaction_read_only = on" : "RESET default_transaction_read_only"}`),
      async empty(owner) {
        await this.drop();
        await run(`CREATE DATABASE ${guest}${owner ? ` OWNER ${guest}` : ""}`);
      },
      tables: () => tables(guest),
      // As an operator would have made them, with a row of an earlier time.
      ownTables: () =>
        inside(async (sql) => {
          await sql.unsafe(`
            CREATE TABLE "user" ("id" TEXT PRIMARY KEY NOT NULL, "name" TEXT, "email" TEXT UNIQUE, "emailVerified" TIMESTAMP, "image" TEXT);
            CREATE TABLE "account" ("userId" TEXT NOT NULL REFERENCES "user"("id") ON DELETE CASCADE, "type" TEXT NOT NULL, "provider" TEXT NOT NULL, "providerAccountId" TEXT NOT NULL, "refresh_token" TEXT, "access_token" TEXT, "expires_at" INTEGER, "token_type" TEXT, "scope" TEXT, "id_token" TEXT, "session_state" TEXT, PRIMARY KEY ("provider", "providerAccountId"));
            CREATE TABLE "session" ("sessionToken" TEXT PRIMARY KEY NOT NULL, "userId" TEXT NOT NULL REFERENCES "user"("id") ON DELETE CASCADE, "expires" TIMESTAMP NOT NULL);
            CREATE TABLE "verificationToken" ("identifier" TEXT NOT NULL, "token" TEXT NOT NULL, "expires" TIMESTAMP NOT NULL, PRIMARY KEY ("identifier", "token"));
            INSERT INTO "user" ("id", "email") VALUES ('an-old-id', 'person@example.org');
            GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO ${guest};`);
        }),
      change: (statement) => inside((sql) => sql.unsafe(statement)),
      // Does `fn` while somebody else holds the table.
      held: (fn) =>
        inside((sql) =>
          sql.begin(async (tx) => {
            await tx`LOCK TABLE "user"`;
            await fn();
          }),
        ),
      users: () => inside(async (sql) => (await sql`SELECT "id", "email" FROM "user"`).map((r) => `${r.id} ${r.email}`)),
    },
    async tls(on) {
      await run(`ALTER SYSTEM SET ssl = ${on}`);
      await run("SELECT pg_reload_conf()");
      await tlsIs(on);
    },
    async changePassword() {
      const next = nasty("the next database password");
      await run(`ALTER ROLE ${role} PASSWORD ${quote(next)}`);
      file("db/password", `${next}\n`);
      await run(`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE usename = ${quote(parts.username)}`);
    },
  };
}

// ── The server, laid out and started as in the image ─────────────────────────
const built = layOut(dir, path.join(tmp, "app"));

function start(env) {
  const s = startServer(built, env);
  cleanups.unshift(s.stop);
  return s;
}
const quiet = (s) => Object.entries(marks).filter(([, m]) => s.out.includes(m)).map(([name]) => name);

async function main() {
  const db = await database();
  const id = await startIdentity();
  cleanups.unshift(id.close);
  const mailPassword = nasty("the mail password");
  const login = { user: "sender", password: mailPassword };
  const cert = { key: readFileSync(path.join(tmp, "srv.key"), "utf8"), cert: readFileSync(path.join(tmp, "srv.crt"), "utf8") };
  const mail = await startMailServer({ login, cert });
  cleanups.unshift(mail.close);
  const serviceToken = secret("IOGRID_SERVICE_TOKEN");

  // One server; the settings of each are only different in `env`.
  const serve = (env) => onFreePorts(async () => {
    const port = await freePort();
    const base = `http://127.0.0.1:${port}`;
    const s = start({
      PORT: String(port),
      AUTH_URL: base,
      AUTH_TRUST_HOST: "true",
      IOGRID_ADMIN_EMAILS: "person@example.org",
      IOGRID_ADMIN_HOST: "localhost",
      IOGRID_IDENTITY_SVC_URL: id.url,
      IOGRID_SITE_URL: "https://site.example.org",
      EMAIL_FROM: "no-reply@example.org",
      ...env,
    });
    await ready(s, `${base}/healthz`);
    return Object.assign(s, { base });
  });

  // What the probes of a cluster ask, and the first page, which needs no database.
  const answers = async ({ base }) => {
    const [ready, alive, first] = await Promise.all(["/readyz", "/healthz", "/account"].map((p) => fetch(base + p, { signal: AbortSignal.timeout(3_000) }).then((r) => r.status, () => "no answer in 3 s")));
    return `ready ${ready}, alive ${alive}, page ${first}`;
  };
  const YES = "ready 200, alive 200, page 200";
  const NOT_YET = "ready 503, alive 200, page 200";

  // What a browser does with a sign-in link, in one browser of its own.
  function browser(base) {
    const go = newBrowser(base);
    return {
      go,
      async ask(box = mail, email = "person@example.org", headers = {}, signal) {
        const { csrfToken } = await (await go(`${base}/api/auth/csrf`)).json();
        const before = box.mails.length;
        const asked = await go(`${base}/api/auth/signin/nodemailer`, {
          method: "POST",
          headers: { "content-type": "application/x-www-form-urlencoded", ...headers },
          body: new URLSearchParams({ csrfToken, email, callbackUrl: base }),
          signal,
        });
        const { status } = asked;
        const to = asked.headers.get("location") ?? "";
        // The mail leaves after the answer.
        for (const end = Date.now() + 5_000; to.includes("/verify-request") && box.mails.length === before && Date.now() < end; ) await sleep(50);
        const link = box.mails.length > before && box.mails.at(-1).text.match(/https?:\/\/\S+\/api\/auth\/callback\/nodemailer\?[^\s"<>]+/);
        return link ? link[0].replaceAll("&amp;", "&") : { status, to, problem: `no mail; answer ${status} to ${to}` };
      },
      async open(link) {
        if (link.problem) return link;
        // The link in a mail of the website leads to a page with a button, which posts.
        const back = await go(link, { method: app === "web" ? "POST" : "GET" });
        const answer = await go(`${base}/api/auth/session`);
        const session = await answer.json();
        return { user: session?.user, renewed: answer.headers.getSetCookie(), problem: `callback ${back.status} to ${back.headers.get("location")}` };
      },
    };
  }
  const signIn = async (base) => {
    const b = browser(base);
    return { go: b.go, ...(await b.open(await b.ask())) };
  };

  const all = "account,session,user,verificationToken";
  // A server waits for its tables for some seconds only, and a busy machine may
  // need more: they are there, or the log says why not.
  const settled = (tables, ...servers) =>
    eventually("the tables, or the reason", async () => (await tables()) === all || servers.some((s) => s.out.includes("tables are not ready")));

  // ── Everything in files; two servers start at once on the empty database ──
  const files = {
    NODE_EXTRA_CA_CERTS: db.guest.ca,
    DATABASE_BINDING_DIR: db.dir,
    SETTINGS_FILES: `AUTH_SECRET=${file("auth", `${secret("AUTH_SECRET")}\n`)} IOGRID_SERVICE_TOKEN=${file("token", serviceToken)}`,
    GOOGLE_CLIENT_SECRET_FILE: file("google", secret("GOOGLE_CLIENT_SECRET")),
    EMAIL_SERVER_HOST_FILE: file("mail-host", "127.0.0.1\n"),
    EMAIL_SERVER_PORT_FILE: file("mail-port", `${mail.port}\n`),
    EMAIL_SERVER_USER_FILE: file("mail-user", "sender\n"),
    EMAIL_SERVER_PASSWORD_FILE: file("mail-password", `${mailPassword}\n`),
  };
  const [s, other] = await Promise.all([serve(files), serve(files)]);
  const { base } = s;
  await settled(db.tables, s, other);
  check("two servers at once make the tables of the empty database", (await db.tables()) === all && !/tables are not ready/.test(s.out + other.out), s.out + other.out);

  await eventually("the servers to be ready", async () => (await answers(s)) === YES && (await answers(other)) === YES).catch(() => {});
  check("both are ready then", (await answers(s)) === YES && (await answers(other)) === YES, `${await answers(s)}; ${await answers(other)}`);

  const page = app === "web" ? "/home" : "/people/macs";
  const anonymous = await fetch(base + page, { redirect: "manual" });
  check(`${page} needs a sign-in`, anonymous.status === 307, `${anonymous.status}`);
  const first = await signIn(base);
  check("a person signs in by e-mail", first.user?.email === "person@example.org", first.problem);
  const paths = await db.encrypted();
  check("the server uses Postgres with this login over TLS", paths.length > 0 && paths.every(Boolean), `${paths}`);
  check("the mail login was only sent over TLS", mail.logins.length > 0 && mail.logins.every((l) => l.encrypted));
  // The middleware runs in the edge runtime, which has its own process.env.
  const inside = await first.go(base + page);
  check(`${page} opens with the session`, inside.status === 200, `${inside.status} ${inside.headers.get("location")}`);
  // An answer that arrives after a sign-out must not bring a session with it.
  const renewed = [...first.renewed, ...inside.headers.getSetCookie(), ...(await first.go(`${base}/account`)).headers.getSetCookie()];
  check("only the sign-in gives a session", !renewed.some((c) => c.includes("session-token")), renewed.map((c) => c.split("=")[0]).join(", "));
  const elsewhere = await signIn(other.base);
  check("the other server knows the same person", !!first.user?.id && elsewhere.user?.id === first.user.id, `${elsewhere.user?.id}, not ${first.user?.id}`);
  other.stop();

  // The operator's program for a ready link, in the pod: with the settings of the
  // server, and in its folder. For Next.js 127.0.0.1 is localhost, also in a link.
  const site = base.replace("127.0.0.1", "localhost");
  const readyLink = (env, ...args) =>
    new Promise((done) =>
      execFile(process.execPath, ["sign-in-link.cjs", ...args], { cwd: built.site, env: { AUTH_URL: site, ...env, IOGRID_IDENTITY_SVC_URL: id.url } }, (err, out, says) =>
        done({ code: err?.code ?? 0, link: out.trim(), says: says.trim() })));
  if (app === "web") {
    const link = await browser(base).ask();
    const reader = browser(base);
    for (const method of ["HEAD", "GET", "GET"]) await reader.go(link, { method });
    const looked = await reader.go(link);
    const page = await looked.text();
    check("whoever only reads a sign-in link sees a page with a button", looked.status === 200 && page.includes('<form method="post">') && page.includes("person@example.org") && !page.includes("<script src"), `${looked.status} ${page}`);
    const elsewhere = await reader.go(link, { method: "POST", headers: { "sec-fetch-site": "cross-site" } });
    check("the button of another website does nothing", elsewhere.status === 200, `${elsewhere.status}`);
    const opened = await Promise.all([browser(base), browser(base)].map((b) => b.open(link)));
    check("the link still works after that, for one of two browsers", opened.filter((b) => b.user?.email === "person@example.org").length === 1, opened.map((b) => b.problem).join("; "));

    id.invited = ["person@example.org"];
    const made = await readyLink(files, " Person@Example.org", "168", "/provider?tab=1");
    const through = made.link ? await browser(base).open(made.link) : {};
    check("a ready link signs a person in, with the settings and the database of the server", made.code === 0 && through.user?.email === "person@example.org" && through.problem?.endsWith(`to ${site}/provider?tab=1`), `${made.says}; ${through.problem}`);
    check("beside the link it says only until when", /^good once, until 20\S+Z$/.test(made.says), made.says);
    check("and that is the time that was asked for", Math.abs(Date.parse(made.says.split(" ").at(-1)) - Date.now() - 168 * 3_600_000) < 60_000, made.says);
    for (const [what, args, why] of [
      ["an address that is not invited", ["stranger@example.org", "1", "/customer"], "not invited"],
      ["more than seven days", ["person@example.org", "169", "/customer"], "usage"],
      ["no time", ["person@example.org", "0", "/customer"], "usage"],
      ["a time that is no number", ["person@example.org", "soon", "/customer"], "usage"],
      ["a page of another website", ["person@example.org", "1", "https://other.example/"], "not one of this website"],
      ["one that only looks like ours", ["person@example.org", "1", "//other.example/"], "not one of this website"],
      ["another one of that kind", ["person@example.org", "1", "/\\other.example/"], "not one of this website"],
    ]) {
      const none = await readyLink(files, ...args);
      check(`there is no ready link for ${what}`, none.code === 1 && none.link === "" && none.says.includes(why), JSON.stringify(none));
    }
    const shut = await readyLink({ ...files, DATABASE_BINDING_DIR: "/nowhere" }, "person@example.org", "1");
    check("nor without a database", shut.code === 1 && shut.link === "", JSON.stringify(shut));
    id.invited = [];

    const asked = id.asked.at(-1);
    check("identity-svc is asked for the person, with the service token", asked?.path === "/internal/v1/users/sign-in" && asked.authorization === `Bearer ${serviceToken}` && asked.email === "person@example.org");
    const two = [browser(base), browser(base)];
    const links = [];
    for (const b of two) links.push(await b.ask(mail, "New.Person@example.org"));
    const both = await Promise.all(two.map((b, i) => b.open(links[i])));
    check("two first sign-ins of a person at the same moment are one person", !!both[0].user?.id && both[0].user.id === both[1].user?.id, both.map((b) => b.problem).join("; "));
    const odd = await browser(base).ask(mail, '"person"@example.org');
    check("no link goes to an address that can be read in two ways", !!odd.problem);
  }

  // identity-svc decides about each mail, and nobody else. A mail of the website it
  // counts before the link is made, one of the console only after the answer.
  const atConsole = app === "admin";
  const steps = (from) => id.mails.slice(from).map((m) => [m.step || "/", m.counted].join(" ").trim()).join();
  const asks = atConsole ? "/,/leaves" : "/";
  const givenBack = `${asks},/failed ${!atConsole}`;
  const settles = (what, from, want) => eventually(what, () => steps(from) === want, 25).then(() => true, () => false);
  let from = id.mails.length;
  await browser(base).ask(mail, " Person@Example.org", { "x-forwarded-for": "198.51.100.1, 203.0.113.7" });
  let abouts = id.mails.slice(from);
  check("identity-svc is asked about a mail, with the service token", abouts.every((a) => a.authorization === `Bearer ${serviceToken}` && a.email === "person@example.org" && a.console === atConsole), JSON.stringify(abouts.map((a) => ({ ...a, authorization: undefined }))));
  check("it is asked again only when it has not counted the mail", steps(from) === asks, steps(from));
  check("and hears what the proxies say about where the person is", abouts.every((a) => a.forwardedFor === "198.51.100.1, 203.0.113.7"), abouts.map((a) => a.forwardedFor).join("; "));
  from = id.mails.length;
  await browser(base).ask();
  abouts = id.mails.slice(from);
  check("without a proxy it hears the address of the peer", abouts.length > 0 && abouts.every((a) => /^(::ffff:)?127\.0\.0\.1$/.test(a.forwardedFor)), abouts.map((a) => a.forwardedFor).join("; "));
  const program = { "x-auth-return-redirect": "1" };
  // Next.js writes localhost for 127.0.0.1. The door of the website is /in, and /account leads there.
  const saysWhy = (answer, error) => answer.status === 302 && /^http:\/\/(127\.0\.0\.1|localhost):\d+$/.test(answer.to.replace(`${atConsole || answer.to.includes("/account?") ? "/account" : "/in"}?error=${error}`, ""));

  id.mayMail = 202;
  from = id.mails.length;
  const allowed = await browser(base).ask();
  check("a mail that is not counted yet leaves when identity-svc says so", typeof allowed === "string" && steps(from) === "/,/leaves", allowed.problem ?? steps(from));
  id.leaves = 429;
  from = id.mails.length;
  const stays = await browser(base).ask();
  check("otherwise it stays here, and the answer is the same", stays.status === 302 && stays.to?.includes("/api/auth/verify-request") && steps(from) === "/,/leaves", stays.problem ?? "a mail");
  id.leaves = 204;
  id.mayMail = 204;

  // What is counted has sent a mail, or is given back.
  mail.full = true;
  from = id.mails.length;
  await browser(base).ask();
  check("a mail that the mail server refuses is given back", await settles("the count to be given back", from, givenBack), steps(from));
  mail.full = false;
  mail.silent = true;
  from = id.mails.length;
  const began = Date.now();
  const silent = await browser(base).ask();
  const took = (Date.now() - began) / 1_000;
  check("a mail server that says nothing is waited for eight seconds, and the page says that there is no mail", saysWhy(silent, "Configuration") && took > 7 && took < 11, `${took} s; ${silent.problem ?? "a mail"}`);
  check("what identity-svc has counted for it is given back", await settles("the count to be given back", from, atConsole ? "/" : givenBack), steps(from));
  mail.silent = false;
  // Somebody asks and goes away before the answer.
  const goesAway = async () => {
    const gone = new AbortController();
    const asked = new Promise((arrived) => {
      id.wait = async () => {
        id.wait = () => {};
        arrived(undefined);
        await sleep(300);
      };
    });
    const answer = browser(base).ask(mail, "person@example.org", {}, gone.signal).then(() => "an answer", () => "none");
    await Promise.race([asked, answer]); // a site that does not ask answers at once
    id.wait = () => {};
    gone.abort();
    return answer;
  };
  const mails = mail.mails.length;
  from = id.mails.length;
  const [heard] = [await goesAway(), await settles("the questions", from, asks)];
  await eventually("the mail", () => mail.mails.length === mails + 1, 10).catch(() => {});
  check("a person who does not wait for the answer gets the mail", heard === "none" && steps(from) === asks && mail.mails.length === mails + 1, `${heard}; ${steps(from)}; ${mail.mails.length - mails} mails`);
  mail.full = true;
  from = id.mails.length;
  await goesAway();
  check("and it is given back when it does not leave", await settles("the count to be given back", from, givenBack), steps(from));
  mail.full = false;

  const page2 = await (await browser(base).go(`${base}/api/auth/verify-request?provider=nodemailer&type=email`)).headers.get("location");
  const sent = atConsole ? "/account/verify-request?" : "/in?";
  check("the page after that promises no mail", (page2 ?? "").includes(sent) && (await (await fetch(`${base}${sent}type=email`)).text()).includes("If this address can get a sign-in link now"), `${page2}`);
  id.mayMail = 429;
  for (const email of ["person@example.org", "nobody@example.org"]) {
    const over = await browser(base).ask(mail, email);
    check(`over the limit ${email} gets no mail, and the page says why`, saysWhy(over, "TooManyLinks"), over.problem ?? "a mail");
    const told = await browser(base).ask(mail, email, program);
    check(`a program that asks for ${email} gets the status 429`, told.status === 429, told.problem ?? "a mail");
  }
  id.mayMail = 503;
  const without = await browser(base).ask();
  check("without identity-svc there is no mail, and the page says so", saysWhy(without, "MailNotSent"), without.problem ?? "a mail");
  check("the log says that identity-svc did not answer, and names nobody", s.out.includes("identity-svc does not say whether a sign-in link may be made: the answer is 503") && !s.out.includes("person@example.org"), s.out);
  id.mayMail = 204;
  const two = await browser(base).ask(mail, "person@example.org,example.com");
  check("what is not one plain address gets no mail", typeof two !== "string", "a mail");
  if (app === "admin") {
    const stranger = await browser(base).ask(mail, "stranger@example.org");
    const listed = await browser(base).ask(mail, "person@example.org", program);
    check("nobody but an administrator gets a link, and the answer is the same", stranger.status === 302 && stranger.to?.includes("/api/auth/verify-request") && typeof listed === "string", stranger.problem ?? "a mail");
  }

  // The image is built once for every installation.
  const shown = async (p) => (await fetch(base + p)).text();
  if (app === "web") {
    check("/proxy says that it is not open yet", (await shown("/proxy")).includes("Internet for companies is not open yet."));
    check("/robots.txt shows the address of this installation", (await shown("/robots.txt")).includes(`${base}/sitemap.xml`));
    // Only iogrid.org has the server behind this script, and only while it runs.
    const counts = async (more) => {
      const site = await serve({ ...files, ...more });
      const page = await (await fetch(site.base)).text();
      site.stop();
      if (!page.includes("</html>")) throw new Error("the start page did not come whole");
      return page.includes("/_m/script.js");
    };
    check("the visitor count is loaded on iogrid.org while it is switched on", await counts({ AUTH_URL: "https://iogrid.org", IOGRID_COUNTS_VISITS: "on" }));
    check("the visitor count is not loaded on iogrid.org without its setting", !(await counts({ AUTH_URL: "https://iogrid.org" })));
    check("the visitor count is loaded nowhere else, whatever the setting says", !(await counts({ IOGRID_COUNTS_VISITS: "on" })));
  } else check("/account links to the website of this installation", (await shown("/account")).includes("https://site.example.org"));

  await db.changePassword();
  await sleep(500);
  const second = await signIn(base);
  check("a sign-in works after a new database password", second.user?.email === "person@example.org", second.problem);
  const last = mail.mails.length;
  mail.slow = 3_000;
  await goesAway();
  const told = Date.now();
  s.end();
  await eventually("the server to end", () => s.code !== undefined, 40).catch(() => {});
  const ended = (Date.now() - told) / 1_000;
  check("a server that is told to end sends the mail on its way first, and ends within 30 seconds", s.code === 0 && ended < 30 && mail.mails.length === last + 1, `code ${s.code} after ${ended} s, ${mail.mails.length - last} mails`);
  s.stop();
  check("no secret in the output", quiet(s).length === 0, quiet(s).join(", "));
  check("there is output", s.out.includes("Ready"), s.out);

  // ── A mail server without STARTTLS never gets the login ───────────────────
  const open = await startMailServer({ login });
  cleanups.unshift(open.close);
  const plain = { AUTH_SECRET: secret("a plain secret"), IOGRID_SERVICE_TOKEN: serviceToken, EMAIL_SERVER_HOST: "127.0.0.1" };
  const relay = await startMailServer();
  cleanups.unshift(relay.close);
  const relayed = { ...plain, EMAIL_SERVER_PORT: String(relay.port) };

  // ── sslmode in the address, for a role that may only read and write ───────
  await db.guest.empty(false);
  await db.guest.ownTables();
  const known = await serve({ ...plain, DATABASE_URL: db.guest.address("sslmode=require"), EMAIL_SERVER_PORT: String(open.port), EMAIL_SERVER_USER: login.user, EMAIL_SERVER_PASSWORD: login.password });
  const refused = await browser(known.base).ask(open);
  check("no mail and no login go to a mail server without STARTTLS", !!refused.problem && open.logins.length === 0, `${open.logins.length} logins`);
  known.stop();
  const kept = await serve({ ...relayed, DATABASE_URL: db.guest.address("sslmode=require") });
  const b = browser(kept.base);
  const old = await b.open(await b.ask(relay));
  check("tables that are there stay as they are, and the person in them", old.user?.email === "person@example.org" && (await db.guest.users()).join() === "an-old-id person@example.org", `${old.problem}; ${await db.guest.users()}`);
  check("without EMAIL_SERVER_USER the mail goes out and no login is sent", relay.mails.length > 0 && relay.logins.length === 0, `${relay.mails.length} mails, ${relay.logins.length} logins`);
  const modes = await db.guest.encrypted();
  check("sslmode=require is TLS", modes.length > 0 && modes.every(Boolean), `${modes}`);
  if (app === "web") {
    id.invited = ["person@example.org"];
    for (const [query, works] of [["sslmode=require", true], [`sslmode=verify-full&sslrootcert=${encodeURIComponent(db.guest.ca)}`, true], ["sslmode=verify-full", false], ["sslmode=none", false]]) {
      const made = await readyLink({ ...relayed, DATABASE_URL: db.guest.address(query), AUTH_URL: kept.base }, "person@example.org", "1");
      const got = made.link ? await browser(kept.base).open(made.link) : { problem: made.says };
      check(`a ready link with ${query.replace(/&.*/, " and a CA")} ${works ? "works" : "is not made"}`, (got.user?.email === "person@example.org") === works, got.problem);
      check("and nothing of the address of the database is shown", quiet({ out: made.link + made.says }).length === 0);
    }
    id.invited = [];
  }
  check("a role that may not make tables is no problem then", !kept.out.includes("tables are not ready"), kept.out);
  await db.guest.change(`REVOKE INSERT ON "verificationToken" FROM guest_${app}`);
  const [taken, questions] = [relay.mails.length, id.mails.length];
  const unwritten = await browser(kept.base).ask(relay);
  const back = await settles("the count to be given back", questions, atConsole ? "/" : givenBack);
  await sleep(2_000);
  check("a link that is not in the database is not mailed, and not counted", saysWhy(unwritten, "Configuration") && back && relay.mails.length === taken, `${unwritten.problem ?? "a mail"}; ${steps(questions)}; ${relay.mails.length - taken} mails`);
  kept.stop();

  // ── Tables made by hand that lack something ───────────────────────────────
  const lacking = `ALTER TABLE "user" DROP COLUMN "image", DROP CONSTRAINT "user_email_key";`;
  const complete = `ALTER TABLE "user" ADD COLUMN "image" TEXT, ADD CONSTRAINT "user_email_key" UNIQUE ("email");`;
  await db.guest.empty(false);
  await db.guest.ownTables();
  await db.guest.change(lacking);
  const unable = await serve({ ...relayed, DATABASE_URL: db.guest.address("sslmode=require") });
  check("the log says what the tables lack when it cannot be added", unable.out.includes("the tables are not ready: the database lacks user.image, a unique index on user.email, which cannot be added: "), unable.out);
  check("it is not ready while something is missing, and its pages answer", (await answers(unable)) === NOT_YET, await answers(unable));
  await db.guest.change(`${complete} REVOKE DELETE ON "verificationToken" FROM guest_${app}`);
  check("nor while its login may not use up a sign-in link", (await answers(unable)) === NOT_YET, await answers(unable));
  await eventually("a line about the right", () => unable.out.includes("the database lacks the right to DELETE in verificationToken, which cannot be added: ")).catch(() => {});
  check("the log says that too", unable.out.includes("the database lacks the right to DELETE in verificationToken, which cannot be added: "), unable.out);
  await db.guest.onlyReads(true);
  await db.guest.change(`GRANT DELETE ON "verificationToken" TO guest_${app}`);
  check("nor while the database only reads", (await answers(unable)) === NOT_YET, await answers(unable));
  await db.guest.onlyReads(false);
  check("it is ready once somebody has added it all", (await answers(unable)) === YES, await answers(unable));
  await db.guest.drop();
  check("it stays ready when the database is away after that", (await answers(unable)) === YES, await answers(unable));
  unable.stop();

  // ── Ready only with a database ────────────────────────────────────────────
  const early = await serve({ ...relayed, DATABASE_URL: db.guest.address("sslmode=require") });
  check("a server is not ready before its database is there, and its pages answer", (await answers(early)) === NOT_YET, await answers(early));
  await db.guest.empty(true);
  await eventually("the server to be ready", async () => (await answers(early)) === YES).catch(() => {});
  check("it is ready when the database has come, with its tables", (await answers(early)) === YES && (await db.guest.tables()) === all, `${await answers(early)}; tables ${await db.guest.tables()}`);
  early.stop();

  // ── A connection that dies without a word ────────────────────────────────
  // Between a server and the database. While `dead`, a new connection is taken and
  // nothing answers; freeze() does that to those that are open, for good.
  const pairs = new Set();
  let dead = true;
  const between = net.createServer((c) => {
    c.on("error", () => {});
    const pair = [c];
    pairs.add(pair);
    if (dead) return;
    const on = db.guest.connect();
    pair.push(on.on("error", () => c.destroy()));
    c.pipe(on).pipe(c);
  });
  const freeze = () => {
    for (const [c, on] of pairs) {
      c.unpipe().pause();
      on?.unpipe().pause();
    }
  };
  between.listen(0, "127.0.0.1");
  await eventually("a port", () => between.address());
  const through = { ...relayed, DATABASE_URL: db.guest.address("sslmode=require", `127.0.0.1:${between.address().port}`) };
  // The driver gives up a connection that never began after 30 s, and one that did never.
  const soon = (s) => eventually("a yes", async () => (await answers(s)) === YES, 15).catch(() => {});

  await db.guest.empty(false);
  await db.guest.ownTables();
  const waiting = await serve(through);
  check("a database that takes the call and says nothing is no database, within the time of a probe", (await answers(waiting)) === NOT_YET, await answers(waiting));
  dead = false;
  await soon(waiting);
  check("it is ready soon after new connections work", (await answers(waiting)) === YES, await answers(waiting));
  await eventually("a line about it", () => waiting.out.includes("no answer for")).catch(() => {});
  check("the log says that nothing answered at the start", waiting.out.includes("the tables are not ready: no answer for 20 seconds"), waiting.out);
  waiting.stop();

  await db.guest.empty(false);
  await db.guest.ownTables();
  await db.guest.change(lacking);
  const cutOff = await serve(through);
  check("it is not ready through this way either while something is missing", (await answers(cutOff)) === NOT_YET && cutOff.out.includes("the database lacks user.image"), `${await answers(cutOff)}; ${cutOff.out}`);
  freeze();
  await db.guest.change(complete);
  await soon(cutOff);
  check("it is ready although the connections it had are dead", (await answers(cutOff)) === YES, await answers(cutOff));
  cutOff.stop();
  for (const pair of pairs) for (const c of pair) c.destroy();
  between.close();

  // ── Without a database ────────────────────────────────────────────────────
  const none = await serve(relayed);
  check("without a database it never gets ready, and the log says why", (await answers(none)) === NOT_YET && none.out.includes("/readyz stays at 503: neither DATABASE_URL nor DATABASE_BINDING_DIR is set"), `${await answers(none)}; ${none.out}`);
  none.stop();
  await db.guest.empty(true);
  await db.guest.ownTables();
  await db.guest.change(lacking + all.split(",").map((t) => `ALTER TABLE "${t}" OWNER TO guest_${app};`).join(""));
  await db.guest.held(async () => {
    const busy = await serve({ ...relayed, DATABASE_URL: db.guest.address("sslmode=require") });
    await eventually("a line about the table", () => busy.out.includes("tables are not ready")).catch(() => {});
    check("a start that waits for a table leaves no session waiting in the database", busy.out.includes("which cannot be added: canceling statement due to lock timeout"), busy.out);
    busy.stop();
  });
  const mended = await serve({ ...relayed, DATABASE_URL: db.guest.address("sslmode=require") });
  const m = browser(mended.base);
  // Only web can take a new person here: admin has a list.
  const somebody = app === "web" ? "somebody.new@example.org" : "person@example.org";
  const after = await m.open(await m.ask(relay, somebody));
  check("what the tables lack is added, and a person signs in", after.user?.email === somebody && !mended.out.includes("tables are not ready"), `${after.problem}; ${mended.out}`);
  mended.stop();

  // What a start on an empty database comes to.
  async function tables(query) {
    await db.guest.empty(true);
    const s = await serve({ ...relayed, DATABASE_URL: db.guest.address(query) });
    await settled(db.guest.tables, s);
    const problem = s.out.match(/the tables are not ready: (.*)/)?.[1];
    // The tables were made on a connection that is gone; a sign-in keeps one.
    if (!problem) await browser(s.base).ask(relay);
    const how = await db.guest.encrypted();
    s.stop();
    return { made: await db.guest.tables(), problem, how };
  }
  const ca = encodeURIComponent(db.guest.ca);
  const trusted = await tables(`sslmode=verify-full&sslrootcert=${ca}`);
  check("sslmode=verify-full with the CA of the server works", trusted.made === all && trusted.how.length > 0 && trusted.how.every(Boolean), trusted.problem);
  const stranger = await tables("sslmode=verify-full");
  check("sslmode=verify-full refuses a server of another CA", stranger.made === "" && !!stranger.problem, stranger.made);
  await db.tls("off");
  const strict = await tables("sslmode=require");
  check("sslmode=require refuses a server without TLS", strict.made === "" && !!strict.problem, strict.made);
  const easy = await tables("sslmode=prefer");
  check("sslmode=prefer takes a server without TLS", easy.made === all && easy.how.length > 0 && !easy.how.some(Boolean), `${easy.problem}; tables ${easy.made}; encrypted ${easy.how}`);
  await db.tls("on");

  // ── Settings that cannot be right ─────────────────────────────────────────
  const twice = start({ AUTH_SECRET: plain.AUTH_SECRET, AUTH_SECRET_FILE: file("twice", "x") });
  await eventually("the refusal", () => twice.code !== undefined);
  check("refuses a secret that is set twice", twice.code === 1 && twice.out.includes("AUTH_SECRET and AUTH_SECRET_FILE are both set"), twice.out);
  check("names no value then", quiet(twice).length === 0);

  // The second address is a valid URL, with a part of the password as the host.
  for (const [what, before] of [["cannot be parsed", ""], ["is misread", "x@"]]) {
    const badPort = await freePort();
    const password = `${before}${secret(`half a password (${what})`)}/${secret(`the other half (${what})`)}`;
    const bad = start({ PORT: String(badPort), AUTH_URL: base, AUTH_SECRET: "x", DATABASE_URL: `postgres://user:${password}@localhost:1/x` });
    await eventually("a line about the address", () => bad.out.includes("DATABASE_URL is not a valid address"));
    // Next.js goes on after an error in instrumentation.ts, but answers nothing:
    // the new pod never gets ready and the old one stays.
    const ready = await fetch(`http://127.0.0.1:${badPort}/readyz`).then((r) => r.status, () => "no answer");
    check(`a server with an address that ${what} never gets ready`, ready !== 200, `${ready}`);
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
