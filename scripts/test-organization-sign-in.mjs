#!/usr/bin/env node
// test-organization-sign-in.mjs — starts the built server of web or admin as its
// image does and signs people in at an OpenID Connect issuer of the
// installation's own: the button on the page, the issuer, the way back. Then
// every answer of an issuer that must sign nobody in. The issuer is a small one
// with real keys and tokens; identity-svc is a stand-in. NextAuth does not ask
// for the keys (src/lib/organization.ts says why that is allowed), so there is no
// case here of a token with a wrong signature: it would be taken.
//
// Usage: node scripts/test-organization-sign-in.mjs web|admin
//   needs what test-web-from-files.mjs needs, but changes no setting of the
//   Postgres server: it makes one database and removes it.

import { spawnSync } from "node:child_process";
import { createHash, generateKeyPairSync, randomBytes, randomUUID, sign } from "node:crypto";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import https from "node:https";
import { createRequire } from "node:module";
import { tmpdir } from "node:os";
import path from "node:path";
import { setTimeout as sleep } from "node:timers/promises";
import { fileURLToPath } from "node:url";

import { eventually, layOut, newBrowser, ready, startIdentity, startServer } from "./built-app.mjs";
import { freePort, onFreePorts } from "./free-port.mjs";

const app = process.argv[2];
if (app !== "web" && app !== "admin") {
  console.error("usage: test-organization-sign-in.mjs web|admin");
  process.exit(2);
}
const dir = path.join(path.dirname(fileURLToPath(import.meta.url)), "..", app);
const postgres = createRequire(path.join(dir, "package.json"))("postgres");
const tmp = mkdtempSync(path.join(tmpdir(), "organization-"));
const cleanups = [() => rmSync(tmp, { recursive: true })];
let failed = 0;

function check(what, ok, detail = "") {
  console.log(`${ok ? "ok   " : "FAIL "} ${what}${ok || !detail ? "" : `: ${detail}`}`);
  if (!ok) failed++;
}

const CLIENT = "grid";
const SECRET = randomBytes(12).toString("hex");
const BUTTON = "Sign in with Example & Sons";
const inside = app === "web" ? "/provider" : "/providers";
/** Where one signs in, and the button for a link by mail there. */
const [DOOR, LINK] = app === "web" ? ["/in", "Send me the link"] : ["/account", "Send magic link"];

// ── The issuer ───────────────────────────────────────────────────────────────
async function startIssuer() {
  const cert = path.join(tmp, "issuer.crt");
  const made = spawnSync("openssl", ["req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1", "-subj", "/CN=localhost", "-addext", "subjectAltName=DNS:localhost", "-keyout", `${cert}.key`, "-out", cert], { encoding: "utf8" });
  if (made.status !== 0) throw new Error(`openssl: ${made.stderr}`);
  const { privateKey, publicKey } = generateKeyPairSync("rsa", { modulusLength: 2048 });
  const part = (v) => Buffer.from(JSON.stringify(v)).toString("base64url");
  const token = (claims) => {
    const text = `${part({ alg: "RS256", typ: "JWT", kid: "a-key" })}.${part(claims)}`;
    return `${text}.${sign("sha256", Buffer.from(text), privateKey).toString("base64url")}`;
  };

  const grants = new Map();
  const issuer = { cert, url: "", asked: [], problems: [], tokens: [] };
  const server = https.createServer({ key: readFileSync(`${cert}.key`), cert: readFileSync(cert) }, async (req, res) => {
    let body = "";
    for await (const d of req) body += d;
    issuer.asked.push(req.url);
    const answer = (status, v) => {
      res.writeHead(status, { "content-type": "application/json" });
      res.end(JSON.stringify(v));
    };
    const [, realm, what] = req.url.match(/^\/realms\/(\w+)\/(.*)$/) ?? [];
    if (what === ".well-known/openid-configuration") {
      // The realm "mute" says nothing, "liar" calls itself by the name of the
      // right one, and "open" has the token at an address without TLS.
      if (realm === "mute") return;
      return answer(200, {
        issuer: realm === "open" ? issuer.realm("open") : issuer.url,
        authorization_endpoint: `${issuer.url}/auth`,
        token_endpoint: realm === "open" ? `${issuer.url.replace("https:", "http:")}/token` : `${issuer.url}/token`,
        userinfo_endpoint: `${issuer.url}/userinfo`,
        jwks_uri: `${issuer.url}/keys`,
        response_types_supported: ["code"],
        id_token_signing_alg_values_supported: ["RS256"],
        code_challenge_methods_supported: ["S256"],
        authorization_response_iss_parameter_supported: true,
      });
    }
    if (what === "keys") return answer(200, { keys: [{ ...publicKey.export({ format: "jwk" }), kid: "a-key", alg: "RS256", use: "sig" }] });
    if (what !== "token") return answer(404, {});
    const form = new URLSearchParams(body);
    const grant = grants.get(form.get("code"));
    grants.delete(form.get("code"));
    const wrong = [
      !grant && "the code",
      req.headers.authorization !== `Basic ${Buffer.from(`${CLIENT}:${SECRET}`).toString("base64")}` && "the client and its secret",
      form.get("grant_type") !== "authorization_code" && "the kind of the grant",
      form.get("redirect_uri") !== grant?.redirect_uri && "the return address",
      createHash("sha256").update(form.get("code_verifier") ?? "").digest("base64url") !== grant?.code_challenge && "the PKCE verifier",
    ].filter(Boolean);
    if (wrong.length) {
      issuer.problems.push(...wrong);
      return answer(400, { error: "invalid_grant" });
    }
    const tokens = { access_token: randomUUID(), refresh_token: randomUUID(), id_token: token(grant.claims) };
    issuer.tokens.push(...Object.values(tokens));
    const all = { ...tokens, token_type: "Bearer", expires_in: 300, scope: "openid profile email", ...grant.odd };
    if (!grant.stops) return answer(200, all);
    res.writeHead(200, { "content-type": "application/json" });
    res.write(JSON.stringify(all).slice(0, 20));
  });
  await new Promise((r) => server.listen(0, "localhost", r));
  cleanups.unshift(() => server.close());
  const { port } = server.address();
  issuer.realm = (name) => `https://localhost:${port}/realms/${name}`;
  issuer.url = issuer.realm("grid");

  // A person signs in there: returns the address that the browser goes back to.
  // `odd` is what is different in the answer with the tokens; with `stops` it
  // has a beginning and no end.
  issuer.signIn = (address, claims, { iss = issuer.url, odd, stops } = {}) => {
    const q = Object.fromEntries(new URL(address).searchParams);
    const now = Math.floor(Date.now() / 1000);
    const code = randomUUID();
    grants.set(code, { ...q, odd, stops, claims: { iss, aud: CLIENT, azp: CLIENT, iat: now, exp: now + 300, nonce: q.nonce, ...claims } });
    return `${q.redirect_uri}?${new URLSearchParams({ state: q.state, iss, code })}`;
  };
  return issuer;
}

// ── Postgres: an empty database ──────────────────────────────────────────────
async function database() {
  const login = {
    host: process.env.PGHOST ?? "localhost",
    port: Number(process.env.PGPORT ?? 5432),
    username: process.env.PGUSER ?? "postgres",
    password: process.env.PGPASSWORD ?? "postgres",
    max: 1,
    onnotice: () => {},
  };
  const name = `organization_${app}`;
  const admin = postgres({ ...login, database: "postgres" });
  await admin.unsafe(`DROP DATABASE IF EXISTS ${name} WITH (FORCE)`);
  await admin.unsafe(`CREATE DATABASE ${name}`);
  cleanups.unshift(async () => {
    await admin.unsafe(`DROP DATABASE ${name} WITH (FORCE)`);
    await admin.end();
  });
  const sql = postgres({ ...login, database: name });
  cleanups.unshift(() => sql.end());
  const part = encodeURIComponent;
  return { sql, url: `postgres://${part(login.username)}:${part(login.password)}@${login.host}:${login.port}/${name}` };
}

// ── The server, laid out and started as in the image ─────────────────────────
const built = layOut(dir, path.join(tmp, "app"));

async function main() {
  const issuer = await startIssuer();
  const { sql, url: databaseUrl } = await database();
  const identity = await startIdentity();
  cleanups.unshift(identity.close);
  const secretFile = path.join(tmp, "client-secret");
  writeFileSync(secretFile, `${SECRET}\n`, { mode: 0o600 });

  const serve = (env) => onFreePorts(async () => {
    const port = await freePort();
    // Next.js makes localhost of 127.0.0.1 in some places, and the return address
    // has to be the same everywhere.
    const base = `http://localhost:${port}`;
    const s = startServer(built, {
      PORT: String(port),
      AUTH_URL: base,
      AUTH_TRUST_HOST: "true",
      AUTH_SECRET: "a secret of this test",
      DATABASE_URL: databaseUrl,
      IOGRID_ADMIN_EMAILS: "person@example.org",
      IOGRID_ADMIN_HOST: "localhost",
      IOGRID_IDENTITY_SVC_URL: identity.url,
      IOGRID_SERVICE_TOKEN: "service",
      ...env,
    });
    cleanups.unshift(s.stop);
    await ready(s, `${base}/healthz`);
    return Object.assign(s, { base });
  });
  const at = (url) => ({
    NODE_EXTRA_CA_CERTS: issuer.cert,
    IOGRID_OIDC_ISSUER: url,
    IOGRID_OIDC_CLIENT_ID: CLIENT,
    IOGRID_OIDC_CLIENT_SECRET_FILE: secretFile,
    IOGRID_OIDC_NAME: BUTTON,
  });

  // Opens the page and returns the button. Pressed as in a browser without
  // JavaScript, it sends the form around it and returns where that leads to.
  const read = (s) => s.replaceAll("&quot;", '"').replaceAll("&#x27;", "'").replaceAll("&lt;", "<").replaceAll("&gt;", ">").replaceAll("&amp;", "&");
  async function button({ base }, go) {
    const page = `${base}${DOOR}?${new URLSearchParams({ callbackUrl: inside })}`;
    const html = await (await go(page)).text();
    const form = html.match(/<form\b.*?<\/form>/gs)?.find((f) => read(f).includes(BUTTON));
    if (!form) throw new Error(`there is no button on the page: ${html}`);
    const body = new FormData();
    for (const [input] of form.matchAll(/<input\b[^>]*>/g)) {
      const attribute = (name) => read(input.match(new RegExp(` ${name}="([^"]*)"`))?.[1] ?? "");
      body.set(attribute("name"), attribute("value"));
    }
    return async () => {
      const r = await go(page, { method: "POST", body });
      return r.headers.get("location") ?? `no address, only ${r.status}`;
    };
  }
  const session = async ({ base }, go) => (await (await go(`${base}/api/auth/session`)).json())?.user;

  async function signIn(server, claims, { change = (back) => back, by, go = newBrowser(server.base), press, ...how } = {}) {
    const to = await (press ?? (await button(server, go)))();
    const back = await (by ?? go)(change(issuer.signIn(to, claims, how)));
    return { go, to, location: back.headers.get("location"), user: await session(server, go) };
  }

  // ── Without the settings ──────────────────────────────────────────────────
  const none = await serve({ EMAIL_SERVER_HOST: "127.0.0.1" });
  const before = await (await fetch(`${none.base}${DOOR}`)).text();
  check("without the settings the page has the link by email and no other button", before.includes(LINK) && !/organization|Continue with/.test(before.replace(/<script\b.*?<\/script>/gs, "")));
  none.stop();

  // ── With them ─────────────────────────────────────────────────────────────
  const s = await serve(at(issuer.url));
  const page = read(await (await fetch(`${s.base}${DOOR}`)).text());
  check("the page has the button, and no field for an email without a mail server", page.includes(BUTTON) && !page.includes(LINK));
  await eventually("the tables", async () => (await sql`SELECT count(*)::int AS n FROM pg_tables WHERE schemaname = 'public'`)[0].n === 4);
  const known = randomUUID();
  await sql`INSERT INTO "user" ("id", "email") VALUES (${known}, 'person@example.org')`;

  const person = { sub: "1", name: "A Person", email: "Person@Example.org", email_verified: true };
  const { email_verified: _, ...silent } = person;
  const { email: __, ...nameless } = person;
  const now = Math.floor(Date.now() / 1000);
  // With what the log of the server says about each: refused for another reason
  // would prove nothing.
  const refusals = [
    ["a token for another client", 'unexpected JWT "aud"', { ...person, aud: "another" }],
    ["a token for two clients, issued to the other one", 'unexpected ID Token "azp"', { ...person, aud: [CLIENT, "another"], azp: "another" }],
    ["a token of another issuer", 'unexpected JWT "iss"', { ...person, iss: issuer.realm("other") }],
    ["a token with the issuer's name written differently", 'unexpected JWT "iss"', { ...person, iss: `${issuer.url}/` }],
    ["a token with another nonce", 'unexpected ID Token "nonce"', { ...person, nonce: "another" }],
    ["a token without a nonce", 'JWT "nonce" (nonce) claim missing', { ...person, nonce: undefined }],
    ["a token that is too old", 'unexpected JWT "exp"', { ...person, iat: now - 7200, exp: now - 3600 }],
    ["an answer with another state", 'unexpected "state" response parameter', person, { change: (back) => back.replace(/state=[^&]*/, "state=another") }],
    ["an answer of another issuer", 'unexpected "iss" (issuer) response parameter', person, { change: (back) => back.replace(/iss=[^&]*/, "iss=https%3A%2F%2Fother.example") }],
    ["an answer in another browser", "state value could not be parsed", person, { by: newBrowser(s.base) }],
    // An error of NextAuth carries the whole answer in these two.
    ["an answer without an ID token", '"response" body "id_token" property must be a string', person, { odd: { id_token: undefined } }],
    ["an answer with a kind of token that nobody knows", "unsupported `token_type` value", person, { odd: { token_type: "another" } }],
    ["an answer that stops in the middle", "TimeoutError", person, { stops: true }],
  ];
  for (const [what, why, claims, how] of refusals) {
    const from = s.out.length;
    const r = await signIn(s, claims, how);
    for (let i = 0; i < 20 && !s.out.slice(from).includes(why); i++) await sleep(100);
    check(`refused: ${what}`, !r.user && r.location === `${s.base}${DOOR}?error=Configuration` && s.out.slice(from).includes(why), `${r.location}; ${JSON.stringify(r.user)}; ${s.out.slice(from)}`);
  }
  {
    const from = s.out.length;
    const change = (back) => back.replace(/code=[^&]*/, "error=invalid_scope&error_description=Not+for+A+Person");
    const r = await signIn(s, person, { change });
    for (let i = 0; i < 20 && !s.out.slice(from).includes("invalid_scope"); i++) await sleep(100);
    const log = s.out.slice(from);
    check("the issuer's own no is in the log, without its sentence", !r.user && log.includes("invalid_scope") && !log.includes("Not for"), `${r.location}; ${log}`);
  }
  for (const [what, claims] of [
    ["an address that is not verified", { ...person, email_verified: false }],
    ["an address without a word about it", silent],
    ["an address with a word that is no yes", { ...person, email_verified: "false" }],
    ["a person without an address", nameless],
    ["an address with a space before it", { ...person, email: " person@example.org" }],
    ["an address that is another one in small letters", { ...person, email: "person@example.or\u212a" }],
    ["two addresses in one", { ...person, email: "person@example.org,other@example.org" }],
  ]) {
    const r = await signIn(s, claims);
    const text = r.location === `${s.base}/account?error=AddressNotProven` && (await (await r.go(r.location.replace("/account?", `${DOOR}?`))).text());
    check(`refused, and the page says why: ${what}`, !r.user && !!text && text.includes("your organization has not given us a verified email address"), `${r.location}; ${JSON.stringify(r.user)}`);
  }
  const users = async () => (await sql`SELECT "id" || ' ' || "email" AS u FROM "user" ORDER BY "email"`).map((r) => r.u).join();
  check("none of them made a user or got to identity-svc", (await users()) === `${known} person@example.org` && identity.asked.length === 0, `${await users()}; ${JSON.stringify(identity.asked)}`);
  check("none of them is in the output by name or address", !/A Person|person@/i.test(s.out), s.out);

  const first = await signIn(s, person);
  const asked = Object.fromEntries(new URL(first.to).searchParams);
  check("the issuer is asked for a code, with PKCE, state and nonce", first.to.startsWith(`${issuer.url}/auth?`) && asked.response_type === "code" && asked.client_id === CLIENT && asked.code_challenge_method === "S256" && !!asked.code_challenge && !!asked.state && !!asked.nonce && /\bopenid\b.*\bemail\b/.test(asked.scope), first.to);
  check("the return address is /api/auth/callback/organization", asked.redirect_uri === `${s.base}/api/auth/callback/organization`, asked.redirect_uri);
  check("a person with a verified address signs in and gets back to the page", first.user?.email === "person@example.org" && first.location === s.base + inside, `${first.location}; ${JSON.stringify(first.user)}`);
  check("as the one who had the address before", first.user?.id === known, first.user?.id);
  const opened = await first.go(s.base + inside);
  check(`${inside} opens with the session`, opened.status === 200, `${opened.status} ${opened.headers.get("location")}`);
  if (app === "web") {
    const q = identity.asked.at(-1);
    check("identity-svc is asked by the address, as after a link by email", identity.asked.length === 1 && q?.kind === "magic_link" && q.email === "person@example.org" && q.email_verified === true && q.subject === undefined, JSON.stringify(q));
  }
  const again = await signIn(s, person);
  check("the next time it is the same person", again.user?.id === known, again.location);

  // One address is one person, whoever is signed in in the browser and whatever
  // the number at the issuer is. Who a session belongs to, and for whom
  // identity-svc was asked, with the id in the table of the app.
  const who = ({ user }) => {
    const q = app === "web" ? identity.asked.at(-1) : { email: user?.email, name: user?.name, web_id: user?.id };
    return { id: user?.id, is: [user?.name, user?.email, q?.name, q?.email].join(), same: !!user?.id && q?.web_id === user.id };
  };
  const inOneBrowser = newBrowser(s.base);
  const tab = await button(s, inOneBrowser); // open before the first one signs in
  await signIn(s, person, { go: inOneBrowser });
  const second = { sub: "2", name: "Second", email: "second@example.org", email_verified: true };
  const beside = who(await signIn(s, second, { go: inOneBrowser, press: tab }));
  check("who signs in where another one is signed in is somebody else", beside.same && beside.id !== known && beside.is === "Second,second@example.org,Second,second@example.org", JSON.stringify(beside));
  const alone = who(await signIn(s, second));
  check("and stays the same one in another browser", alone.id === beside.id && alone.is === beside.is, JSON.stringify(alone));

  // The number of the person stays, the address is a new one.
  const moved = await signIn(s, { ...person, email: "other@example.org" });
  const other = who(moved);
  check("a new address at the issuer is another person here", other.same && ![known, beside.id].includes(other.id) && other.is === "A Person,other@example.org,A Person,other@example.org", JSON.stringify(other));
  const heir = who(await signIn(s, { ...person, sub: "3", name: "Heir" }));
  check("who has the address now has its account, under the own name", heir.id === known && heir.is === "Heir,person@example.org,Heir,person@example.org", JSON.stringify(heir));
  const stored = JSON.stringify([await sql`SELECT * FROM "user"`, await sql`SELECT * FROM "account"`, await sql`SELECT * FROM "session"`]);
  check("there is one row for each address, and nothing of an account at the issuer", (await users()) === `${other.id} other@example.org,${known} person@example.org,${beside.id} second@example.org` && stored.endsWith(",[],[]]") && !issuer.tokens.some((t) => stored.includes(t)), stored);
  if (app === "admin") {
    const door = await moved.go(s.base + inside);
    check("who has no address on the list of administrators any more stays outside", door.status === 403, `${door.status}`);
    const stranger = await signIn(s, { sub: "4", email: "stranger@example.org", email_verified: true, roles: ["admin"], groups: ["admin"] });
    const closed = await stranger.go(s.base + inside);
    check("a role at the issuer makes nobody an administrator", stranger.user?.email === "stranger@example.org" && closed.status === 403, `${closed.status}`);
  }

  const { csrfToken } = await (await again.go(`${s.base}/api/auth/csrf`)).json();
  await again.go(`${s.base}/api/auth/signout`, { method: "POST", body: new URLSearchParams({ csrfToken }) });
  check("a sign-out ends the session", !(await session(s, again.go)));
  check("the issuer got what it needs every time", issuer.problems.length === 0, issuer.problems.join(", "));
  check("neither the client secret nor a token is in the output", ![SECRET, ...issuer.tokens].some((m) => s.out.includes(m)));
  s.stop();

  // ── An issuer that cannot be used: nobody is sent there, and the page stays ─
  for (const [what, url] of [
    ["is not there", "https://localhost:1/realms/grid"],
    ["takes the call and says nothing", issuer.realm("mute")],
    ["calls itself by another name", issuer.realm("liar")],
  ]) {
    const other = await serve(at(url));
    const go = newBrowser(other.base);
    const from = Date.now();
    const to = await (await button(other, go))();
    const seconds = (Date.now() - from) / 1000;
    check(`an issuer that ${what} is not used`, seconds < 20 && to.endsWith(`${DOOR}?error=Configuration`) && (await (await go(to.replace(/^\//, `${other.base}/`))).text()).includes("The sign-in did not work"), `${to} after ${seconds} s`);
    other.stop();
  }
  const open = await serve(at(issuer.realm("open")));
  const r = await signIn(open, person, { iss: issuer.realm("open") });
  check("no code and no secret go to an address without TLS", !r.user && r.location?.endsWith(`${DOOR}?error=Configuration`) && open.out.includes("the issuer names an address without TLS"), `${r.location}; ${open.out}`);
}

try {
  await main();
} catch (err) {
  check("the test ran to its end", false, err.stack);
}
for (const c of cleanups) await c();
process.exit(failed ? 1 : 0);
