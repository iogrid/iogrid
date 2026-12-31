/**
 * Sign-in with a code by mail, on an installation that is closed
 * (docs/adr/0010-invited-only.md): with the real services, a real browser and a
 * stand-in for the service that mails the codes. The steps build on each other.
 */
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";

import { type Browser, devices, expect, type Page, test } from "@playwright/test";
import postgres from "postgres";

import { startNotices } from "./notices";
import { type Installation, openLink, startInstallation } from "./services";

test.describe.configure({ mode: "serial" });

const run = Date.now().toString(36);
const ANN = `ann.${run}@example.org`;
const BEN = `ben.${run}@example.org`;
const EVE = `eve.${run}@example.org`; // a stranger
const BOSS = `boss.${run}@example.org`; // an administrator
const POD = "the.token-of.this_pod";
const CLOSED = { IOGRID_PRIVATE_BETA: "true" };

const tmp = mkdtempSync(path.join(tmpdir(), "codes-"));
let grid: Installation;
let mails: Awaited<ReturnType<typeof startNotices>>;
let browser: Browser;
let codes: Record<string, string>;
let phone: Page;

test.beforeAll(async ({ browser: b }) => {
  test.setTimeout(300_000);
  browser = b;
  mails = await startNotices(POD);
  writeFileSync(path.join(tmp, "token"), `${POD}\n`);
  codes = { ...CLOSED, IOGRID_NOTICE_URL: mails.url, IOGRID_NOTICE_TOKEN_PATH: path.join(tmp, "token") };
  grid = await startInstallation([BOSS]);
});
test.afterEach(async ({}, info) => {
  if (info.status !== info.expectedStatus) console.log(grid?.log());
});
test.afterAll(async () => {
  await grid?.stop();
  mails?.close();
  rmSync(tmp, { recursive: true, force: true });
});

const onPhone = async () => (await browser.newContext({ ...devices["Pixel 7"] })).newPage();
const onLaptop = async () => (await browser.newContext()).newPage();
const session = async (page: Page) => (await (await page.request.get(`${grid.webUrl}/api/auth/session`)).json())?.user;
const field = (page: Page) => page.getByLabel("Six digits from the mail");
const not = (code: string) => (code === "000000" ? "000001" : "000000");

/** From the page that somebody wants to see to the one that asks for the code; what it says. */
async function askForCode(page: Page, email: string, wants = "/home") {
  await page.goto(`${grid.webUrl}${wants}`);
  await page.getByLabel("Your mail address").fill(email);
  await page.getByRole("button", { name: "Send me the code" }).click();
  await expect(page.getByRole("status").first()).toHaveText(
    `If ${email} is invited, a code is on its way there. If not, you are on the list now, and we write to you.`,
  );
  await expect(field(page)).toBeFocused();
  return read(page, email);
}

/** The words of the page, without the address and the seconds. */
const read = async (page: Page, email: string) =>
  (await page.locator("main").innerText()).replaceAll(email, "<address>").replace(/in \d+ s/, "in <n> s");

/** Types the code, and reads what is wrong with it. */
async function wrong(page: Page, code: string, says: RegExp) {
  await field(page).clear();
  await field(page).fill(code); // the last figure sends it
  await expect(field(page)).toBeEditable();
  await expect(page.getByRole("alert").filter({ hasText: says })).toBeVisible();
  expect(await session(page)).toBeUndefined();
}

async function inIdentity<T>(fn: (sql: postgres.Sql) => Promise<T>) {
  const sql = postgres(grid.db("identity"), { max: 1 });
  try {
    return await fn(sql);
  } finally {
    await sql.end();
  }
}
const workspacesOf = (email: string) =>
  inIdentity((sql) => sql`SELECT w.id FROM workspaces w JOIN identifiers i ON i.user_id = w.owner_user_id WHERE i.email = ${email}`);

test("without a service that mails codes there is the link; with one, the code", async () => {
  const page = await onLaptop();
  await page.goto(`${grid.webUrl}/account`);
  await expect(page.getByRole("button", { name: "Send me the link" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Send me the code" })).toHaveCount(0);

  await grid.identity.stop();
  await grid.identity.start(codes);
  grid.identity.run([grid.identity.command.file, "invited", "add", ANN, BEN, BOSS], CLOSED);
  for (const web of [grid.web, grid.web2]) {
    await web.stop();
    await web.start(CLOSED);
  }
  await page.goto(`${grid.webUrl}/account`);
  await expect(page.getByRole("button", { name: "Send me the code" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Send me the link" })).toHaveCount(0);

  // Without a mail server either there is no field at all.
  await grid.web2.stop();
  await grid.web2.start({ ...CLOSED, EMAIL_SERVER_HOST: "", IOGRID_IDENTITY_SVC_URL: "http://127.0.0.1:1" });
  await page.goto(`${grid.web2.url.replace("127.0.0.1", "localhost")}/account`);
  await expect(page.getByText("Nobody can sign in here just now.")).toBeVisible();
  await expect(page.getByRole("textbox")).toHaveCount(0);
  await grid.web2.stop();
  await grid.web2.start(CLOSED);
});

test("on a phone: the code, read somewhere else, leads to the page that she wanted", async () => {
  phone = await onPhone();
  await askForCode(phone, ANN, "/customer/api-keys?from=phone");
  expect(await phone.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  const code = await mails.code(ANN);
  // She was in the mail app, and the phone has loaded the page again.
  await phone.reload();
  await expect(phone.getByRole("status").first()).toContainText(ANN);
  await field(phone).fill(`${code.slice(0, 3)}-${code.slice(3)} `);
  await expect(phone).toHaveURL(`${grid.webUrl}/builds?from=phone`);
  // The same session as after a link: her workspace is there, and a key can be made.
  expect((await session(phone)).email).toBe(ANN);
  await phone.getByLabel("What is the new key for?").fill("a key");
  await phone.getByRole("button", { name: "Make a key" }).click();
  await expect(phone.getByTestId("api-keys-list")).toContainText("a key");
  expect(await workspacesOf(ANN)).toHaveLength(1);
  const cookies = await phone.context().cookies();
  expect(cookies.map((c) => c.name)).toContain("authjs.session-token");
  expect(cookies.map((c) => c.name)).not.toContain("iogrid-code");
});

/** The same two at the console. */
const at = async (page: Page) => (await (await page.request.get(`${grid.adminUrl}/api/auth/session`)).json())?.user?.email;
async function ask(page: Page, email: string) {
  await page.goto(`${grid.adminUrl}/people`);
  await page.getByLabel("Your mail address").fill(email);
  await page.getByRole("button", { name: "Send me the code" }).click();
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("Look in your mail");
  return read(page, email);
}

test("an administrator comes in to the console with a code, on a phone too, and nobody else", async () => {
  for (const page of [await onPhone(), await (await browser.newContext({ ...devices["iPhone 15"], javaScriptEnabled: false })).newPage()]) {
    const n = mails.sent.length;
    await ask(page, BOSS);
    const code = await mails.code(BOSS, n);
    await field(page).fill(not(code));
    await page.getByRole("button", { name: "Sign in", exact: true }).click();
    await expect(page.getByText("This is not the code.")).toBeVisible();
    expect(await at(page)).toBeUndefined();
    await page.reload(); // he was in the mail app
    await field(page).fill(`${code.slice(0, 3)} ${code.slice(3)}`);
    await page.getByRole("button", { name: "Sign in", exact: true }).click();
    await expect(page).toHaveURL(`${grid.adminUrl}/people`);
    expect(await at(page)).toBe(BOSS);
    expect((await page.context().cookies()).map((c) => c.name)).not.toContain("iogrid-admin-code");
    await page.goto(grid.adminUrl);
    await expect(page.getByRole("region", { name: "Before people notice" })).toBeVisible();
  }

  // Everybody reads the same. An invited person gets a code, and with it no way in.
  const ben = await onPhone();
  const n = mails.sent.length;
  const says = await ask(ben, BEN);
  expect(await ask(await onPhone(), EVE)).toBe(says);
  await field(ben).fill(await mails.code(BEN, n));
  await ben.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(ben.getByText("this address is not one of theirs")).toBeVisible();
  expect(await at(ben)).toBeUndefined();
  expect(mails.sent.slice(n).map((mail) => mail.to)).toEqual([BEN]);

  // The code of the website is none here: it belongs to the cookie of the page that has asked.
  const both = await onPhone();
  const m = mails.sent.length;
  await askForCode(both, BOSS);
  const code = await mails.code(BOSS, m);
  await ask(both, BOSS);
  await field(both).fill(code);
  await both.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(both.getByRole("alert")).toBeVisible();
  expect(await at(both)).toBeUndefined();
});

test("who has signed out comes back in, on another replica too", async () => {
  await phone.goto(`${grid.webUrl}/account`);
  await phone.getByRole("button", { name: "Sign out" }).click();
  await expect.poll(() => session(phone)).toBeUndefined();
  await phone.getByRole("banner").getByRole("link", { name: "Sign in", exact: true }).click();
  await expect(phone.getByRole("button", { name: "Send me the code" })).toBeVisible();
  const n = mails.sent.length;
  await askForCode(phone, ANN);
  const code = await mails.code(ANN, n);
  await phone.goto(`${grid.web2.url.replace("127.0.0.1", "localhost")}/account?callbackUrl=customer`); // a link made by hand, without the slash
  await field(phone).fill(code);
  await expect(phone).toHaveURL(`${grid.webUrl}/home`);
  await expect(phone.getByTestId("balance")).toBeVisible();
  expect(await workspacesOf(ANN)).toHaveLength(1);
});

test("the button sends the code without JavaScript, and once more after the line was gone", async () => {
  const plain = await (await browser.newContext({ ...devices["iPhone 15"], javaScriptEnabled: false })).newPage();
  let n = mails.sent.length;
  await plain.goto(`${grid.webUrl}/home`);
  await plain.getByLabel("Your mail address").fill(ANN);
  await plain.getByRole("button", { name: "Send me the code" }).click();
  await expect(plain.getByRole("heading", { name: "Look in your mail." })).toBeVisible();
  await field(plain).fill(await mails.code(ANN, n));
  await plain.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect.poll(async () => (await session(plain))?.email).toBe(ANN);
  await plain.goto(`${grid.webUrl}/home`);
  await expect(plain).toHaveURL(`${grid.webUrl}/home`);

  const page = await onPhone();
  n = mails.sent.length;
  await askForCode(page, ANN);
  const code = await mails.code(ANN, n);
  await page.context().setOffline(true);
  await field(page).fill(code);
  await expect(page.getByRole("alert").filter({ hasText: "Try it again in a minute." })).toBeVisible();
  await expect(field(page)).toHaveValue(code);
  await page.context().setOffline(false);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(page).toHaveURL(`${grid.webUrl}/home`);
});

test("from the first page: \"Sign in\" leads to Home, and nobody is asked for a side", async () => {
  const page = await onPhone();
  await page.goto(grid.webUrl);
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  await page.getByRole("banner").getByRole("link", { name: "Sign in", exact: true }).click();
  await page.getByLabel("Your mail address").fill(ANN);
  const n = mails.sent.length;
  await page.getByRole("button", { name: "Send me the code" }).click();
  await field(page).fill(await mails.code(ANN, n));
  await expect(page).toHaveURL(`${grid.webUrl}/home`);
  await expect(page.getByTestId("balance")).toHaveText("0");
  // The logo leads there from every page, and so does the public page: he is signed in.
  await page.goto(`${grid.webUrl}/macs`);
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("Which computer is it?");
  await page.getByRole("link", { name: "io Grid home" }).click();
  await expect(page).toHaveURL(`${grid.webUrl}/home`);
  for (const other of ["/", "/start", "/customer", "/provider"]) {
    await page.goto(`${grid.webUrl}${other}`);
    await expect(page, other).toHaveURL(`${grid.webUrl}/home`);
  }
});

test("a stranger reads word for word what an invited person reads, and gets no mail", async () => {
  const [ben, eve] = [await onLaptop(), await onLaptop()];
  const n = mails.sent.length;
  expect(await askForCode(eve, EVE)).toBe(await askForCode(ben, BEN));
  const code = await mails.code(BEN, n);
  for (let i = 1; i <= 6; i++) {
    const says = i < 5 ? /This is not the code/ : /Too many wrong tries/;
    for (const page of [ben, eve]) await wrong(page, not(code), says);
    expect(await read(eve, EVE)).toBe(await read(ben, BEN));
  }
  // The right one does not help any more, in this browser or in another one.
  await wrong(ben, code, /Too many wrong tries/);
  const other = await onLaptop();
  await askForCode(other, BEN);
  await wrong(other, code === (await mails.code(BEN, n + 1)) ? not(code) : code, /This is not the code/);
  expect(mails.sent.slice(n).map((m) => m.to)).toEqual([BEN, BEN]);

  // A new one after 30 seconds. It ends the one before it.
  await ben.getByText("No mail there?").click();
  await expect(ben.getByRole("button", { name: /^Send a new code in \d+ s$/ })).toBeDisabled();
  await ben.getByRole("button", { name: "Send a new code", exact: true }).click({ timeout: 40_000 });
  await expect(ben.getByRole("button", { name: /in (30|29|28) s$/ })).toBeDisabled();
  await expect(ben.getByRole("alert").filter({ hasText: /wrong tries/ })).toHaveCount(0);
  const next = await mails.code(BEN, n + 2);
  if (next !== code) await wrong(ben, code, /This is not the code/);
  await field(ben).fill(next);
  await expect(ben).toHaveURL(`${grid.webUrl}/home`);

  // Another address begins again.
  await eve.getByText("No mail there?").click();
  await eve.getByRole("button", { name: "Change it" }).click();
  await expect(eve.getByLabel("Your mail address")).toBeVisible();
});

test("the fifth code of an hour is the last one, for a stranger as for a guest", async () => {
  const said: string[] = [];
  await inIdentity((sql) => sql`DELETE FROM sign_in_codes`);
  for (const email of [BEN, EVE]) {
    await inIdentity((sql) => sql`INSERT INTO sign_in_codes (address, mailbox, browser) SELECT ${email}, ${email}, '' FROM generate_series(1, 4)`);
    const page = await onLaptop();
    const n = mails.sent.length;
    await askForCode(page, email);
    if (email === BEN) await mails.code(BEN, n);
    await page.getByText("No mail there?").click();
    await page.getByRole("button", { name: "Change it" }).click();
    await page.getByLabel("Your mail address").fill(email);
    await page.getByRole("button", { name: "Send me the code" }).click();
    await expect(page.getByRole("alert").filter({ hasText: "Try it again in an hour, or ask us for a ready link." })).toBeVisible();
    said.push(await read(page, email));
  }
  expect(said[0]).toBe(said[1]);
  await inIdentity((sql) => sql`DELETE FROM sign_in_codes`);
});

test("a stranger uses up the codes of an administrator, who still comes in where he has been before", async () => {
  await inIdentity((sql) => sql`DELETE FROM sign_in_codes`);
  const his = await onPhone();
  const comesIn = async () => {
    const n = mails.sent.length;
    await ask(his, BOSS);
    await field(his).fill(await mails.code(BOSS, n));
    await his.getByRole("button", { name: "Sign in", exact: true }).click();
    await expect(his).toHaveURL(`${grid.adminUrl}/people`);
    expect(await at(his)).toBe(BOSS);
  };
  await comesIn();
  await his.context().clearCookies({ name: /session-token/ });
  expect(await at(his)).toBeUndefined();

  await inIdentity((sql) => sql`INSERT INTO sign_in_codes (address, mailbox, browser) SELECT ${BOSS}, ${BOSS}, '' FROM generate_series(1, 5)`);
  const n = mails.sent.length;
  const stranger = await onLaptop();
  await stranger.goto(`${grid.adminUrl}/people`);
  await stranger.getByLabel("Your mail address").fill(BOSS);
  await stranger.getByRole("button", { name: "Send me the code" }).click();
  await expect(stranger.getByText("Too many codes were asked for")).toBeVisible();
  expect(mails.sent.length).toBe(n);
  await comesIn();
  await inIdentity((sql) => sql`DELETE FROM sign_in_codes`);
});

test("no mail service: a plain sentence for everybody, within ten seconds", async () => {
  test.setTimeout(90_000);
  mails.silent = true;
  const said: string[] = [];
  for (const email of [BEN, EVE]) {
    const page = await onLaptop();
    await page.goto(`${grid.webUrl}/account`);
    await page.getByLabel("Your mail address").fill(email);
    const start = Date.now();
    await page.getByRole("button", { name: "Send me the code" }).click();
    await expect(page.getByRole("alert").filter({ hasText: "Try it again in a minute" })).toBeVisible({ timeout: 10_000 });
    expect(Date.now() - start).toBeLessThan(10_000);
    said.push(await read(page, email));
  }
  expect(said[0]).toBe(said[1]);
  mails.silent = false;
});

test("who is taken off the list does not come in with a code from before; a ready link goes on as it did", async () => {
  const page = await onLaptop();
  const n = mails.sent.length;
  await askForCode(page, ANN);
  const code = await mails.code(ANN, n);
  grid.identity.run([grid.identity.command.file, "invited", "remove", ANN], CLOSED);
  await wrong(page, code, /Use the address of your invitation/);

  const link = grid.web.run([process.execPath, "sign-in-link.cjs", BEN, "1", "/home"]).trim();
  const other = await onLaptop();
  await openLink(other, link);
  await expect(other.getByTestId("balance")).toBeVisible();
  expect((await session(other)).email).toBe(BEN);
});

test("no code, cookie or address is in the log", async () => {
  const log = [grid.identity, grid.web, grid.web2].map((s) => s.log(100_000)).join("\n");
  for (const { code } of mails.sent) expect(log).not.toMatch(new RegExp(`(?<![0-9a-f.])${code}(?![0-9a-f])`));
  expect(log).not.toContain(POD);
  expect(log).toContain("the address is not invited");
});
