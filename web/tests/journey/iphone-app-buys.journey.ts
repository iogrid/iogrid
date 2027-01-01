/**
 * The wallet of the iPhone app, without an iPhone: the calls that mobile/iphone/App/Wallet.swift and Pass.swift make, as
 * they make them, through the public rules of api.iogrid.org to the real services, with a stand-in for Ping. The steps
 * build on each other.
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
const MONTHS = "/api/v1/customer/billing/vpn-months";

type Answer = { status: number; answer: any };
type Session = { access_token: string; refresh_token: string; user: { id: string } };

const tmp = mkdtempSync(path.join(tmpdir(), "iphone-"));
const codes = { IOGRID_PRIVATE_BETA: "true", IOGRID_NOTICE_URL: "", IOGRID_NOTICE_TOKEN_PATH: path.join(tmp, "token") };
const sold = { IOGRID_VPN_MONTH_SOLD: "true" };
const called = new Set<string>();
const refusals: Record<string, Answer> = {};
let grid: Installation;
let mails: Awaited<ReturnType<typeof startNotices>>;
let ann: Session;
let home: string;

test.beforeAll(async () => {
  test.setTimeout(300_000);
  mails = await startNotices(POD);
  codes.IOGRID_NOTICE_URL = mails.url;
  writeFileSync(codes.IOGRID_NOTICE_TOKEN_PATH, `${POD}\n`);
  grid = await startInstallation([]);
  await grid.identity.stop();
  await grid.identity.start(codes);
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

/** Without what belongs to somebody: an address, a token, the page where one pays. */
const clean = (answer: unknown) =>
  JSON.parse(JSON.stringify(answer).replace(/(ann|ben|cat|eve)\.[0-9a-z]+(@example\.org)?/g, (_, __, at = "") => `you${at}`), (key, value) =>
    typeof value !== "string" ? value : /_token$/.test(key) ? "a.token" : ["pay_at", "receipt"].includes(key) ? value.replace(/^.*\/pay\/.*$/, "https://pay.example/1") : value,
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
function refused(name: string, said: Answer, status: number, code: string) {
  expect({ status: said.status, code: said.answer.code }, name).toEqual({ status, code });
  refusals[name] = said;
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
const buyMonth = (paid: string, most: string, of = home, token = ann.access_token) => wallet("POST", MONTHS, { workspace_id: of, paid, most }, token);

/** Month.paid: a fingerprint of a fingerprint. */
const print = (what: string, of: string) => createHash("sha256").update(`ioGrid VPN month, ${what}\n${of}`).digest("hex");
const paid = (month: string) => print("paid", print("open", month));
/** MonthCode.month(1), and the one after it. */
const month = print("code", Array.from(randomBytes(20), (byte) => "0123456789ABCDEFGHJKMNPQRSTVWXYZ"[byte % 32]).join(""));
const nextMonth = print("next", month);

/** An iPhone, as the VPN knows it: Identity.customer, in the name space that the app has. */
function iPhone() {
  const number = String(Math.floor(1e15 + Math.random() * 9e15));
  const space = readFileSync(path.join(APP, "App/Identity.swift"), "utf8").match(/UUID\(uuidString: "([^"]+)"\)/)![1]!;
  const b = createHash("sha1").update(Buffer.from(space.replaceAll("-", ""), "hex")).update(number).digest().subarray(0, 16);
  b[6] = (b[6]! & 0x0f) | 0x50;
  b[8] = (b[8]! & 0x3f) | 0x80;
  return { number, customer: b.toString("hex").replace(/^(.{8})(.{4})(.{4})(.{4})(.{12})$/, "$1-$2-$3-$4-$5") };
}
const mine = iPhone();
const plan = (of = mine) => call("GET", `/v1/vpn/customers/${of.customer}/plan`, undefined, { "X-API-Key": of.number });
const useMonth = (by = mine, more: { back?: boolean } = {}) => call("POST", "/v1/vpn/months", { api_key: by.number, secret: month, kind: "iphone", ...more });
const others = Array.from({ length: 10 }, iPhone);
const takeOff = (by: typeof mine, device: string) => call("POST", "/v1/vpn/months/take-off", { api_key: by.number, secret: month, device });

/** What a buyer does on the page of Ping, and what happens to a payment without him. */
const payment = (order: { pay_at: string }) => order.pay_at.split("/").pop()!;
const pays = (order: { pay_at: string }) =>
  fetch(`${grid.ping.url}/pay/${payment(order)}`, { method: "POST", body: new URLSearchParams({ how: "played" }), redirect: "manual" });
const at = (order: { pay_at: string }, what: string) => fetch(`${grid.ping.url}/do/${payment(order)}/${what}`, { method: "POST" });

const price = (item: string, by: number) => inside("billing", (sql) => sql`UPDATE price SET amount = amount + ${by} WHERE item = ${item}`);

// ── the way of a customer ───────────────────────────────────

test("the code from the mail opens the wallet, and nothing else does", async () => {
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

  const before = (await shop()).answer;
  expect(before).toMatchObject({ sells: true, broken: false, topups: [] });
  expect(before).not.toHaveProperty("vpn_month");
  refused("not_sold", await buyMonth(paid(month), "60000000000"), 404, "not_offered");
  for (const service of [grid.billing, grid.vpn]) {
    await service.stop();
    await service.start(sold);
  }
  const { vpn_month } = (await shop()).answer;
  refused("not_enough", await buyMonth(paid(month), vpn_month), 402, "insufficient_credit");
  refused("not_that_many", await buy(randomUUID(), 5), 400, "amount_not_sold");

  const other = await homeOf(await signIn(BEN));
  for (const said of [await balance(other), await shop(other), await buy(randomUUID(), 50, other), await buyMonth(paid(month), vpn_month, other)]) {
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

  expect((await pays(order)).status).toBeLessThan(400);
  await expect.poll(async () => (await shop(home, id)).answer.topups.find((one: { id: string }) => one.id === id)?.state).toBe("added");
  expect((await balance()).answer).toMatchObject({ available: "100000000000", lines: [{ kind: "topup", amount: "100000000000" }] });
  kept("shop", (await shop()).answer);
});

test("a new price is no surprise, and an order that nobody can pay any more has no page", async () => {
  const seen = (await shop()).answer;
  await price("grid", 1);
  await price("vpn_month", 1);
  const dearer = (await buy(randomUUID(), 50)).answer;
  expect(dearer.price).toBeGreaterThan(50 * seen.unit_price); // the app opens no page for it
  refused("new_price", await buyMonth(paid(month), seen.vpn_month), 409, "price_changed");
  await price("grid", -1);
  await price("vpn_month", -1);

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

test("a month of the VPN from the balance, paid once", async () => {
  expect((await plan()).status).toBe(401); // never here: the app shows Plan.unused
  refused("no_month", await useMonth(), 404, "not_found"); // and the iPhone is known from now on
  const free = await plan();
  expect(free).toEqual({ status: 200, answer: { used_bytes: 0, free_bytes: 2_147_483_648 } });
  kept("plan-free", free.answer);

  const { vpn_month } = (await shop()).answer;
  for (let i = 0; i < 2; i++) expect(await buyMonth(paid(month), vpn_month)).toEqual({ status: 200, answer: { charged: vpn_month } });
  const after = (await balance()).answer;
  expect(after.available).toBe(String(100_000_000_000n - BigInt(vpn_month)));
  expect(after.lines[0]).toMatchObject({ kind: "vpn", amount: `-${vpn_month}` });
  kept("balance", after);

  const used = await useMonth();
  expect(used.status).toBe(200);
  kept("plan-paid", used.answer);
  expect((await useMonth()).answer).toEqual(used.answer); // the answer was lost: still one month
  const { months, complete, devices, ...paidPlan } = used.answer;
  expect({ months, devices }).toEqual({ months: 1, devices: [{ device: expect.stringMatching(/^[0-9a-f]{16}$/), kind: "iphone", this: true }] });
  expect((await plan()).answer).toEqual(paidPlan);
});

test("the month is for five iPhones, and one that is taken off makes room", async () => {
  for (const [i, one] of others.slice(0, 4).entries()) {
    const { status, answer } = await useMonth(one);
    expect({ status, months: answer.months, on: answer.devices.length }).toEqual({ status: 200, months: 1, on: i + 2 });
    expect((await plan(one)).answer.paid_until).toBe((await plan()).answer.paid_until);
  }
  const sixth = await useMonth(others[4], { back: true });
  refused("month_full", sixth, 409, "month_full");
  expect((await plan(others[4])).answer).not.toHaveProperty("paid_until");

  // A person with the code makes room, also from an iPhone that is not on the month.
  const first = (await useMonth(others[0])).answer.devices.find((one: { this: boolean }) => one.this).device;
  expect(sixth.answer.devices.map((one: { device: string }) => one.device)).toContain(first);
  expect((await takeOff(others[4]!, first)).status).toBe(204);
  expect((await takeOff(others[4]!, first)).status).toBe(204); // the answer was lost
  expect((await takeOff(others[4]!, "0".repeat(16))).status).toBe(404);
  expect((await useMonth(others[4], { back: true })).status).toBe(200);
  expect((await plan(others[0])).answer).not.toHaveProperty("paid_until");
  refused("taken_off", await useMonth(others[0]), 409, "taken_off");

  // One after the other, a month goes to ten, and the first one is among them.
  for (const one of others.slice(5)) {
    const last = (await useMonth()).answer.devices.findLast((it: { this: boolean }) => !it.this).device;
    expect((await takeOff(mine, last)).status).toBe(204);
    const said = await useMonth(one);
    if (said.status !== 200) refused("month_worn_out", said, 409, "month_worn_out");
  }
  expect(refusals).toHaveProperty("month_worn_out");
  expect((await useMonth()).status).toBe(200);
});

test("the next month that one of them buys is there for all of them", async () => {
  const { vpn_month } = (await shop()).answer;
  const order = (await buy(randomUUID(), 50)).answer;
  await pays(order);
  await expect.poll(async () => (await shop(home, order.id)).answer.topups.find((one: { id: string }) => one.id === order.id)?.state).toBe("added");

  const before = (await useMonth()).answer;
  expect((await buyMonth(paid(nextMonth), vpn_month)).status).toBe(200);
  const on = [];
  for (const one of others) if ((await useMonth(one)).status === 200) on.push(one);
  expect(on).toHaveLength(before.devices.length - 1);
  for (const one of [mine, ...on]) {
    const now = (await useMonth(one)).answer;
    expect(now.months).toBe(2);
    expect(Date.parse(now.paid_until) - Date.parse(before.paid_until)).toBe(30 * 86_400_000);
  }
});

test("ten purchases that nobody pays are enough, and a balance that is stopped buys nothing", async () => {
  test.setTimeout(120_000);
  let said = await buy(randomUUID(), 25);
  for (let i = 0; said.status === 200 && i < 12; i++) said = await buy(randomUUID(), 25);
  refused("too_many_topups", said, 409, "too_many_topups");

  await inside("billing", (sql) => sql`UPDATE credit_account SET frozen_at = now(), frozen_why = 'a test' WHERE workspace_id = ${home}`);
  expect((await balance()).answer.frozen).toBe(true);
  refused("frozen", await buy(randomUUID(), 25), 403, "account_frozen");
  refused("frozen", await buyMonth(paid(randomBytes(32).toString("hex")), (await shop()).answer.vpn_month), 403, "account_frozen");
});

test("she signs out, and nothing answers any more", async () => {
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
    await buyMonth(paid(month), "60000000000"),
  ]) {
    expect(said.status).toBe(401);
  }
});

test("these are the calls of the app, and its words for a no", async () => {
  const [purse, pass] = ["Wallet", "Pass"].map((name) => readFileSync(path.join(APP, `App/${name}.swift`), "utf8")) as [string, string];
  const makes = [
    ...[...purse.matchAll(/"(GET|POST)", "(\/[^"]+)"/g)].map(([, method, url]) => `${method} ${url}`),
    ...[...purse.matchAll(/\bget\("(\/[^"]+)"/g)].map(([, url]) => `GET ${url}`),
    ...[...pass.matchAll(/ask\("(GET|POST)", "([^"]+)"/g)].map(([, method, url]) => `${method} /v1/vpn/${url}`),
  ].map((one) => one.split("?")[0]!.replace(/\\\([^)]*\)/g, "*"));
  expect([...called].sort()).toEqual([...new Set(makes)].sort());

  if (writes) return kept("refusals", refusals);
  const told = JSON.parse(readFileSync(path.join(APP, "tests/answers/refusals.json"), "utf8")) as Record<string, Answer>;
  const word = ([name, { status, answer }]: [string, Answer]) => [name, status, answer.code];
  expect(Object.entries(refusals).map(word)).toEqual(Object.entries(told).map(word));
});
