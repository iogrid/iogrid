/**
 * The sign-in, the VPN and the wallet of the iPhone app, without an iPhone: the calls that App/Account.swift,
 * App/Wallet.swift and Shared/Coordinator.swift in mobile/iphone make, as they make them, through the public rules of
 * api.iogrid.org to the real services, with a stand-in for Ping. Nothing connects here. The steps build on each other.
 *
 * What the services answer is kept in mobile/iphone/tests/answers, where the app's own test reads it. Here every answer
 * must still have the shape of the kept one. To write them again: IPHONE_ANSWERS=write.
 */
import { createHash, randomBytes, randomUUID } from "node:crypto";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";

import { expect, test } from "@playwright/test";
import postgres from "postgres";

import { published } from "./edge";
import { startNotices } from "./notices";
import { type Installation, Service, startInstallation } from "./services";

test.describe.configure({ mode: "serial" });

const run = Date.now().toString(36);
const [ANN, BEN, CAT, EVE] = ["ann", "ben", "cat", "eve"].map((name) => `${name}.${run}@example.org`) as [string, string, string, string];
const POD = "the.token-of.this_pod";
const APP = path.resolve(__dirname, "../../../mobile/iphone");
const TOPUPS = "/api/v1/customer/billing/topups";
const DEVICES = "/api/v1/vpn/devices";

type Answer = { status: number; answer: any };
type Session = { access_token: string; refresh_token: string; user: { id: string } };
/** Who connects: with the key of a device, or with the number of version 2.5. */
type Phone = { key: string; customer_id: string };

const tmp = mkdtempSync(path.join(tmpdir(), "iphone-"));
const codes = { IOGRID_PRIVATE_BETA: "true", IOGRID_NOTICE_URL: "", IOGRID_NOTICE_TOKEN_PATH: path.join(tmp, "token") };
const called = new Set<string>();
/** What the sign-in and the wallet hear, and what the VPN hears. */
const refusals: Record<string, Answer> = {};
const ofVPN: Record<string, Answer> = {};
let grid: Installation;
let mails: Awaited<ReturnType<typeof startNotices>>;
let ann: Session;
let home: string;
let phone: Phone & { id: string };

test.beforeAll(async () => {
  test.setTimeout(300_000);
  mails = await startNotices(POD);
  codes.IOGRID_NOTICE_URL = mails.url;
  writeFileSync(codes.IOGRID_NOTICE_TOKEN_PATH, `${POD}\n`);
  grid = await startInstallation([]);
  await grid.identity.stop();
  await grid.identity.start(codes);
  // The month is only for an old number: the app sells none.
  for (const service of [grid.billing, grid.vpn]) {
    await service.stop();
    await service.start({ IOGRID_VPN_MONTH_SOLD: "true", VPN_DIRECT: "on", VPN_HOMES: "on" });
  }
  invited("add", ANN, BEN, CAT);
});
test.afterEach(async ({}, info) => {
  if (info.status !== info.expectedStatus) console.log(grid?.log());
});
test.afterAll(async () => {
  await grid?.stop();
  mails?.close();
  rmSync(tmp, { recursive: true, force: true });
});

const invited = (what: string, ...who: string[]) => grid.identity.run([grid.identity.command.file, "invited", what, ...who], codes);

async function inside<T>(name: string, fn: (sql: postgres.Sql) => Promise<T>) {
  const sql = postgres(grid.db(name), { max: 1 });
  try {
    return await fn(sql);
  } finally {
    await sql.end();
  }
}

/** One call of the app to https://api.iogrid.org. */
async function call(method: string, url: string, body?: object, headers: Record<string, string> = {}): Promise<Answer> {
  const name = published(method, url);
  const service = Object.values(grid).find((one): one is Service => one instanceof Service && one.name === name);
  if (!service) throw new Error(`api.iogrid.org does not publish ${method} ${url}`);
  called.add(`${method} ${url.split("?")[0]!.replace(/[0-9a-f-]{36}/g, "*")}`);
  const answer = await fetch(service.url + url, {
    method,
    headers: { ...headers, ...(body && { "Content-Type": "application/json" }), "X-Iogrid-From-Outside": "1" },
    body: body && JSON.stringify(body),
  });
  const text = await answer.text();
  return { status: answer.status, answer: text && JSON.parse(text) };
}
const wallet = (method: string, url: string, body?: object, token?: string) =>
  call(method, url, body, { Accept: "application/json", ...(token && { Authorization: `Bearer ${token}` }) });

// ── the kept answers ────────────────────────────────────────

const writes = process.env.IPHONE_ANSWERS === "write";

/** Without what belongs to somebody: an address, a token, a key, the page where one pays. */
const clean = (answer: unknown) =>
  JSON.parse(JSON.stringify(answer).replace(/(ann|ben|cat|eve)\.[0-9a-z]+(@example\.org)?/g, (_, __, at = "") => `you${at}`), (key, value) =>
    typeof value !== "string" ? value : /_token$|^key$/.test(key) ? "a.token" : ["pay_at", "receipt"].includes(key) ? value.replace(/^.*\/pay\/.*$/, "https://pay.example/1") : value,
  );

/** What an answer is made of. A word of ours (a kind, a state) counts as it is, and of a list each sort of entry once. */
function shape(value: unknown): unknown {
  if (Array.isArray(value)) return [...new Set(value.map((one) => JSON.stringify(shape(one))))].sort();
  if (value && typeof value === "object") return Object.fromEntries(Object.entries(value).sort().map(([key, one]) => [key, shape(one)]));
  if (typeof value !== "string") return value === null ? null : typeof value;
  if (/^[0-9a-f-]{36}$|^[0-9a-f]{16}$/.test(value)) return "<id>";
  if (/^-?\d+$/.test(value)) return "<number>";
  if (/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?(Z|[+-]\d\d:\d\d)$/.test(value)) return "<time>";
  return /^[a-z_]+$/.test(value) || value.startsWith("https://") ? value : "<text>";
}

function kept(name: string, answer: unknown) {
  const file = path.join(APP, "tests/answers", `${name}.json`);
  const now = clean(answer);
  if (writes) {
    console.log(`ANSWER ${name} ${JSON.stringify(now)}`);
    return writeFileSync(file, `${JSON.stringify(now, null, 2)}\n`);
  }
  expect(shape(now), `${name}: the app's test knows another answer`).toEqual(shape(JSON.parse(readFileSync(file, "utf8"))));
}

/** Our server says no, and the app has words for it. */
function refused(name: string, said: Answer, status: number, code: string, to = refusals) {
  expect({ status: said.status, code: said.answer.code }, name).toEqual({ status, code });
  to[name] = said;
}

// ── what the app does ───────────────────────────────────────

const ask = (email: string, browser: string) => wallet("POST", "/v1/auth/code", { email, browser });
const enter = (email: string, browser: string, code: string) => wallet("POST", "/v1/auth/code/use", { email, browser, code });
const renew = (session: Session) => wallet("POST", "/v1/auth/refresh", { refresh_token: session.refresh_token });
const secret = () => randomBytes(32).toString("base64");
const not = (code: string) => (code === "000000" ? "000001" : "000000");

/** Asks for a code, and reads it in the mail. */
async function mailed(email: string) {
  const [browser, n] = [secret(), mails.sent.length];
  expect(await ask(email, browser)).toEqual({ status: 202, answer: "" });
  return { browser, code: await mails.code(email, n) };
}

async function signIn(email: string): Promise<Session> {
  const { browser, code } = await mailed(email);
  const { status, answer } = await enter(email, browser, code);
  expect(status).toBe(200);
  return answer;
}

/** Wallet.home(). */
async function homeOf(session: Session): Promise<string> {
  const { answer } = await wallet("GET", "/api/v1/workspaces", undefined, session.access_token);
  const all: { id: { value: string }; owner_user_id?: { value: string } }[] = answer.workspaces ?? [];
  return (all.findLast((one) => one.owner_user_id?.value === session.user.id) ?? all[0])!.id.value;
}

const balance = (of = home, token = ann.access_token) => wallet("GET", `/api/v1/customer/billing/balance?workspace_id=${of}`, undefined, token);
const shop = (of = home, returned = "", token = ann.access_token) => wallet("GET", `${TOPUPS}?workspace_id=${of}${returned && `&returned=${returned}`}`, undefined, token);
const buy = (id: string, units: number, of = home, token = ann.access_token) => wallet("POST", TOPUPS, { id, workspace_id: of, units }, token);
/** Coordinator.session(for:) and plan(of:). The place has no computer here. */
const connect = (by: Phone, to = "ch-zurich", at = "mobile") =>
  call("POST", `/v1/vpn/sessions/${at}`, { api_key: by.key, customer_id: by.customer_id, region: to, client_public_key: secret() });
const plan = (of: Phone) => call("GET", `/v1/vpn/customers/${of.customer_id}/plan`, undefined, { "X-API-Key": of.key });

/** An iPhone with version 2.5: Identity.customer, in the name space that the app has. */
function oldPhone(): Phone {
  const number = String(Math.floor(1e15 + Math.random() * 9e15));
  const space = readFileSync(path.join(APP, "App/Identity.swift"), "utf8").match(/UUID\(uuidString: "([^"]+)"\)/)![1]!;
  const b = createHash("sha1").update(Buffer.from(space.replaceAll("-", ""), "hex")).update(number).digest().subarray(0, 16);
  b[6] = (b[6]! & 0x0f) | 0x50;
  b[8] = (b[8]! & 0x3f) | 0x80;
  return { key: number, customer_id: b.toString("hex").replace(/^(.{8})(.{4})(.{4})(.{4})(.{12})$/, "$1-$2-$3-$4-$5") };
}

/** What version 2.6 does not do: it stands here beside the calls of the app. */
async function beside(service: Service, url: string, body: object, token = "") {
  const answer = await fetch(service.url + url, {
    method: "POST",
    headers: { "Content-Type": "application/json", "X-Iogrid-From-Outside": "1", ...(token && { Authorization: `Bearer ${token}` }) },
    body: JSON.stringify(body),
  });
  expect(answer.status, url).toBe(200);
}

/** A month from her balance for an old number (docs/contracts/vpn-month-v1.md). */
async function buyMonth(of: Phone) {
  const print = (what: string, it: string) => createHash("sha256").update(`ioGrid VPN month, ${what}\n${it}`).digest("hex");
  const month = randomBytes(32).toString("hex");
  const most = (await shop()).answer.vpn_month;
  await beside(grid.gateway, "/api/v1/customer/billing/vpn-months", { workspace_id: home, paid: print("paid", print("open", month)), most }, ann.access_token);
  await beside(grid.vpn, "/v1/vpn/months", { api_key: of.key, secret: month, kind: "iphone" });
}

/** What vpn-svc tells billing-svc of a connection, once a minute while it is on. */
async function uses(gigabytes: number) {
  const answer = await fetch(`${grid.billing.url}/v1/credit/vpn-use`, {
    method: "POST",
    headers: { "Content-Type": "application/json", Authorization: `Bearer ${grid.token}` },
    body: JSON.stringify({ connection: randomUUID(), workspace_id: home, key_id: phone.id, bytes: gigabytes * 2 ** 30, counted: 0 }),
  });
  expect(answer.status).toBe(200);
}

/** What a buyer does on the page of Ping, and what happens to a payment without him. */
const payment = (order: { pay_at: string }) => order.pay_at.split("/").pop()!;
const pays = async (order: { id: string; pay_at: string }) => {
  const { status } = await fetch(`${grid.ping.url}/pay/${payment(order)}`, { method: "POST", body: new URLSearchParams({ how: "played" }), redirect: "manual" });
  expect(status).toBeLessThan(400);
  await expect.poll(async () => (await shop(home, order.id)).answer.topups.find((one: { id: string }) => one.id === order.id)?.state).toBe("added");
};
const at = (order: { pay_at: string }, what: string) => fetch(`${grid.ping.url}/do/${payment(order)}/${what}`, { method: "POST" });

const dearer = (by: number) => inside("billing", (sql) => sql`UPDATE price SET amount = amount + ${by} WHERE item = 'grid'`);

// ── the way of a customer ───────────────────────────────────

test("the digits from the mail open it, and nothing else does", async () => {
  refused("no_address", await ask("not an address", secret()), 400, "invalid_argument");

  const { browser, code } = await mailed(ANN);
  refused("wrong_code", await enter(ANN, browser, not(code)), 403, "permission_denied");
  expect((await enter(ANN, secret(), code)).status).toBe(410); // the right one, but on another iPhone
  const { status, answer } = await enter(ANN, browser, code);
  expect(status).toBe(200);
  kept("session", answer);

  const renewed = await renew(answer);
  expect(renewed.status).toBe(200);
  kept("session-renewed", renewed.answer);
  ann = renewed.answer;
  expect(ann.refresh_token).not.toBe(answer.refresh_token);
});

test("a code too old, too many of them, too many tries, and somebody who is not invited", async () => {
  const old = await mailed(CAT);
  await inside("identity", (sql) => sql`UPDATE sign_in_codes SET asked_at = asked_at - interval '11 minutes' WHERE address = ${CAT}`);
  refused("old_code", await enter(CAT, old.browser, old.code), 410, "not_found");

  const tried = await mailed(CAT);
  for (let i = 1; i < 5; i++) refused("wrong_code", await enter(CAT, tried.browser, not(tried.code)), 403, "permission_denied");
  refused("too_many_tries", await enter(CAT, tried.browser, not(tried.code)), 429, "rate_limited");
  refused("too_many_tries", await enter(CAT, tried.browser, tried.code), 429, "rate_limited");

  // A new code helps at once: nobody has to wait an hour.
  const next = await mailed(CAT);
  invited("remove", CAT);
  refused("not_invited", await enter(CAT, next.browser, next.code), 401, "unauthenticated");

  const n = mails.sent.length;
  for (let i = 1; i <= 5; i++) expect((await ask(EVE, secret())).status).toBe(202);
  refused("too_many_codes", await ask(EVE, secret()), 429, "rate_limited");
  expect(mails.sent).toHaveLength(n); // she is on no list
});

test("the wallet is her own and empty, and nobody else's", async () => {
  kept("workspaces", (await wallet("GET", "/api/v1/workspaces", undefined, ann.access_token)).answer);
  home = await homeOf(ann);
  expect((await balance()).answer).toMatchObject({ available: "0", frozen: false, lines: [] });

  expect((await shop()).answer).toMatchObject({ sells: true, broken: false, topups: [] });
  refused("not_that_many", await buy(randomUUID(), 5), 400, "amount_not_sold");

  const other = await homeOf(await signIn(BEN));
  for (const said of [await balance(other), await shop(other), await buy(randomUUID(), 50, other)]) {
    refused("not_hers", said, 403, "workspace_forbidden");
  }
});

test("she buys GRID: one press is one purchase, and what is paid arrives", async () => {
  const id = randomUUID();
  await grid.ping.stop();
  refused("no_ping", await buy(id, 100), 503, "billing_unavailable");
  await grid.ping.start();

  const { status, answer: order } = await buy(id, 100);
  expect(status).toBe(200);
  kept("order", order);
  expect(order).toMatchObject({ id, amount: "100000000000", state: "waiting", price: 100 * (await shop()).answer.unit_price });
  expect((await buy(id, 100)).answer).toEqual(order);
  expect((await shop()).answer.topups).toHaveLength(1);

  await pays(order);
  expect((await balance()).answer).toMatchObject({ available: "100000000000", lines: [{ kind: "topup", amount: "100000000000" }] });
  kept("shop", (await shop()).answer);
});

test("a new price is no surprise, and an order that nobody can pay any more has no page", async () => {
  const seen = (await shop()).answer;
  await dearer(1);
  expect((await buy(randomUUID(), 50)).answer.price).toBeGreaterThan(50 * seen.unit_price); // the app opens no page for it
  await dearer(-1);

  // The answer to this press was lost on the way, and she presses again much later.
  const id = randomUUID();
  const lost = (await buy(id, 50)).answer;
  await at(lost, "expire");
  await expect.poll(async () => (await shop(home, id)).answer.topups.find((one: { id: string }) => one.id === id)?.pay_at).toBeUndefined();
  const again = await buy(id, 50);
  expect(again.status).toBe(200);
  expect(again.answer).toMatchObject({ id, price: 50 * seen.unit_price });
  expect(again.answer).not.toHaveProperty("pay_at");
  expect((await balance()).answer.available).toBe("100000000000");
});

test("a month that was paid for the number of version 2.5 goes on without a sign-in", async () => {
  const [paid, other] = [oldPhone(), oldPhone()];
  expect((await plan(paid)).status).toBe(401); // never here
  await buyMonth(paid);
  const { status, answer } = await plan(paid);
  expect(status).toBe(200);
  kept("plan-paid", answer);
  expect(Date.parse(answer.paid_until)).toBeGreaterThan(Date.now());
  refused("no_computer", await connect(paid), 503, "no_provider", ofVPN);

  // Without a month the app asks for the sign-in: this is how the number looks when it is over.
  await connect(other);
  expect((await plan(other)).answer).not.toHaveProperty("paid_until");
});

test("her iPhone gets a key of its own and the first GRID, and pays from the balance", async () => {
  const made = await wallet("POST", DEVICES, { name: "iPhone" }, ann.access_token);
  expect(made.status).toBe(201);
  kept("device", made.answer);
  phone = made.answer;
  expect(phone.customer_id).toBe(home);

  const purse = (await wallet("GET", "/api/v1/vpn/balance", undefined, ann.access_token)).answer;
  expect(purse).toEqual({ available: "42000000000", price_per_gb: "1000000000", gift: "given" });
  kept("purse", purse);
  const told = (await plan(phone)).answer;
  expect(told.balance).toEqual({ available: purse.available, price_per_gb: purse.price_per_gb });
  expect(told).not.toHaveProperty("paid_until");
  kept("plan", told);

  // The places, and a computer or a home in one of them: nobody is there.
  expect((await call("GET", "/v1/vpn/regions")).status).toBe(200);
  refused("no_computer", await connect(phone), 503, "no_provider", ofVPN);
  refused("no_computer", await connect(phone, "DE", "home"), 503, "no_provider", ofVPN);

  await uses(2.5);
  const after = (await balance()).answer;
  expect(after).toMatchObject({ available: "39500000000", lines: [{ kind: "vpn_gb", amount: "-2500000000" }, { kind: "grant" }, { kind: "vpn" }, { kind: "topup" }] });
  kept("balance", after);
});

test("her GRID is used up: the VPN goes off and says why, and more GRID brings it back", async () => {
  await uses(1000);
  refused("used_up", await connect(phone), 402, "balance_empty", ofVPN);
  const session = randomUUID();
  await inside("vpn", (sql) => sql`
    INSERT INTO vpn_sessions (id, customer_id, region, primary_provider_id, current_provider_id, key_id, terminated_at, exit_reason)
    VALUES (${session}, ${home}, 'ch-zurich', ${randomUUID()}, ${randomUUID()}, ${phone.id}, now(), 'balance_empty')`);
  const state = await call("GET", `/v1/vpn/sessions/${session}`, undefined, { "X-API-Key": phone.key });
  expect(state).toMatchObject({ status: 200, answer: { ended: "balance_empty", balance: { available: "0" } } });
  kept("state", state.answer);

  await pays((await buy(randomUUID(), 25)).answer);
  expect((await plan(phone)).answer.balance.available).toBe("25000000000");
  refused("no_computer", await connect(phone), 503, "no_provider", ofVPN);
});

test("ten purchases that nobody pays are enough, and a balance that is stopped buys nothing", async () => {
  test.setTimeout(120_000);
  let said = await buy(randomUUID(), 25);
  for (let i = 0; said.status === 200 && i < 12; i++) said = await buy(randomUUID(), 25);
  refused("too_many_topups", said, 409, "too_many_topups");

  await inside("billing", (sql) => sql`UPDATE credit_account SET frozen_at = now(), frozen_why = 'a test' WHERE workspace_id = ${home}`);
  expect((await balance()).answer.frozen).toBe(true);
  refused("frozen", await buy(randomUUID(), 25), 403, "account_frozen");
  expect((await wallet("GET", "/api/v1/vpn/balance", undefined, ann.access_token)).answer.frozen).toBe(true);
  refused("account_stopped", await connect(phone), 403, "account_frozen", ofVPN);
});

test("she signs out: first the key of her iPhone ends, then the sign-in, and nothing answers any more", async () => {
  const off = () => wallet("DELETE", `${DEVICES}/${phone.id}`, undefined, ann.access_token);
  expect(await off()).toEqual({ status: 204, answer: "" });
  expect((await off()).status).toBe(404); // the answer was lost
  refused("key_ended", await connect(phone), 401, "unauthenticated", ofVPN);
  expect((await plan(phone)).status).toBe(401);

  await grid.identity.stop();
  await grid.identity.start({ ...codes, ACCESS_TOKEN_TTL: "3s" });
  ann = (await renew(ann)).answer;
  expect((await balance()).status).toBe(200);

  expect(await wallet("POST", "/v1/auth/sign-out", { refresh_token: ann.refresh_token })).toEqual({ status: 200, answer: { ok: true } });
  refused("signed_out", await renew(ann), 401, "unauthenticated");
  // The access token goes on until its time is over: a quarter of an hour, three seconds here.
  await expect.poll(async () => (await balance()).status).toBe(401);
  for (const said of [
    await wallet("GET", "/api/v1/workspaces", undefined, ann.access_token),
    await balance(),
    await shop(),
    await buy(randomUUID(), 25),
    await wallet("POST", DEVICES, { name: "iPhone" }, ann.access_token),
  ]) {
    expect(said.status).toBe(401);
  }
});

test("these are the calls of the app, and its words for a no", async () => {
  const read = (...files: string[]) => files.map((file) => readFileSync(path.join(APP, file), "utf8")).join("\n");
  const [app, vpn] = [read("App/Account.swift", "App/Wallet.swift"), read("Shared/Coordinator.swift")];
  const makes = [
    ...[...app.matchAll(/"(GET|POST|DELETE)", "(\/[^"]+)"/g)].map(([, method, url]) => `${method} ${url}`),
    ...[...app.matchAll(/\bget\("(\/[^"]+)"/g)].map(([, url]) => `GET ${url}`),
    ...[...vpn.matchAll(/(from: |get\(|path: )"(v1\/[^"]+)"/g)].map(([, how, url]) => `${how === "from: " ? "POST" : "GET"} /${url}`),
  ].map((one) => one.split("?")[0]!.replace(/\\\([^)]*\)/g, "*"));
  expect([...called].sort()).toEqual([...new Set(makes)].sort());

  const word = ([name, { status, answer }]: [string, Answer]) => [name, status, answer.code];
  for (const [file, said] of Object.entries({ refusals, "refusals-vpn": ofVPN })) {
    if (writes) kept(file, said);
    const told = JSON.parse(readFileSync(path.join(APP, "tests/answers", `${file}.json`), "utf8")) as Record<string, Answer>;
    expect(Object.entries(said).map(word), file).toEqual(Object.entries(told).map(word));
  }
});
