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
  grid = await startInstallation([]);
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
const field = (page: Page) => page.getByLabel("The code from the mail");
const signIn = (page: Page) => page.getByRole("button", { name: "Sign in", exact: true });
const not = (code: string) => (code === "000000" ? "000001" : "000000");

/** From the page that somebody wants to see to the one that asks for the code; what it says. */
async function askForCode(page: Page, email: string, wants = "/customer") {
  await page.goto(`${grid.webUrl}${wants}`);
  await page.getByRole("link", { name: "I have an invitation: sign in" }).click();
  await page.getByLabel("Your email address").fill(email);
  await page.getByRole("button", { name: "Send me a code" }).click();
  await expect(page.getByRole("status")).toHaveText(`If ${email} is invited, a code is on its way there. It is good for 10 minutes.`);
  await expect(field(page)).toBeFocused();
  return read(page, email);
}

/** The words of the page, without the address and the seconds. */
const read = async (page: Page, email: string) =>
  (await page.locator("main").innerText()).replaceAll(email, "<address>").replace(/in \d+ s/, "in <n> s");

/** Types the code, and reads what is wrong with it. */
async function wrong(page: Page, code: string, says: RegExp) {
  await field(page).fill(code);
  await signIn(page).click();
  await expect(page.getByRole("alert").filter({ hasText: says })).toBeVisible();
  // The sentence is there a moment before the button has its own word again.
  await expect(page.getByRole("button", { name: "Signing in…" })).toHaveCount(0);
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
  await expect(page.getByRole("button", { name: "Send magic link" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Send me a code" })).toHaveCount(0);

  await grid.identity.stop();
  await grid.identity.start(codes);
  grid.identity.run([grid.identity.command.file, "invited", "add", ANN, BEN], CLOSED);
  for (const web of [grid.web, grid.web2]) {
    await web.stop();
    await web.start(CLOSED);
  }
  await page.goto(`${grid.webUrl}/account`);
  await expect(page.getByRole("button", { name: "Send me a code" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Send magic link" })).toHaveCount(0);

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
  await expect(phone.getByRole("status")).toContainText(ANN);
  await field(phone).fill(`${code.slice(0, 3)}-${code.slice(3)} `);
  await signIn(phone).click();
  await expect(phone).toHaveURL(`${grid.webUrl}/customer/api-keys?from=phone`);
  // The same session as after a link: her workspace is there, and a key can be made.
  expect((await session(phone)).email).toBe(ANN);
  await phone.getByLabel("Label").fill("a key");
  await phone.getByRole("button", { name: "Create key" }).click();
  await expect(phone.getByTestId("api-keys-list")).toContainText("a key");
  expect(await workspacesOf(ANN)).toHaveLength(1);
  const cookies = await phone.context().cookies();
  expect(cookies.map((c) => c.name)).toContain("authjs.session-token");
  expect(cookies.map((c) => c.name)).not.toContain("iogrid-code");
});

test("who has signed out comes back in, on another replica too", async () => {
  await phone.goto(`${grid.webUrl}/account`);
  await phone.getByRole("button", { name: "Sign out" }).click();
  await expect.poll(() => session(phone)).toBeUndefined();
  await phone.locator("main").getByRole("link", { name: "Sign in again" }).click();
  await expect(phone.getByRole("button", { name: "Send me a code" })).toBeVisible();
  const n = mails.sent.length;
  await askForCode(phone, ANN);
  const code = await mails.code(ANN, n);
  await phone.goto(`${grid.web2.url.replace("127.0.0.1", "localhost")}/account?callbackUrl=customer`); // a link made by hand, without the slash
  await field(phone).fill(code);
  await signIn(phone).click();
  await expect(phone).toHaveURL(`${grid.webUrl}/customer`);
  await expect(phone.getByTestId("customer-dashboard")).toBeVisible();
  expect(await workspacesOf(ANN)).toHaveLength(1);
});

test("from the home page: \"Sign in\" leads into the console, and the next time to the side used last", async () => {
  const page = await onPhone();
  await page.goto(grid.webUrl);
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  await page.getByRole("banner").getByRole("link", { name: "Sign in", exact: true }).click();
  await page.getByLabel("Your email address").fill(ANN);
  const n = mails.sent.length;
  await page.getByRole("button", { name: "Send me a code" }).click();
  await field(page).fill(await mails.code(ANN, n));
  await signIn(page).click();
  await expect(page).toHaveURL(`${grid.webUrl}/welcome`);
  await page.getByRole("link", { name: /My machines and earnings/ }).click();
  await expect(page.getByText("You have not added a machine yet.")).toBeVisible();
  // The sign of the console leads to the console, and the public page has the way back.
  await page.getByRole("link", { name: "ig, iogrid home" }).click();
  await expect(page).toHaveURL(`${grid.webUrl}/provider`);
  await page.goto(grid.webUrl);
  await page.getByRole("banner").getByRole("link", { name: "Open ioGrid" }).click();
  await expect(page).toHaveURL(`${grid.webUrl}/provider`);
  await page.goto(`${grid.webUrl}/customer`);
  await expect(page.getByTestId("customer-dashboard")).toBeVisible();
  await page.goto(`${grid.webUrl}/start`);
  await expect(page).toHaveURL(`${grid.webUrl}/customer`);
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
  await expect(ben.getByRole("button", { name: /^Send a new one in \d+ s$/ })).toBeDisabled();
  await ben.getByRole("button", { name: "Send a new one", exact: true }).click({ timeout: 40_000 });
  await expect(ben.getByRole("button", { name: /in (30|29|28) s$/ })).toBeDisabled();
  await expect(ben.getByRole("alert").filter({ hasText: /wrong tries/ })).toHaveCount(0);
  const next = await mails.code(BEN, n + 2);
  if (next !== code) await wrong(ben, code, /This is not the code/);
  await field(ben).fill(next);
  await field(ben).press("Enter");
  await expect(ben).toHaveURL(`${grid.webUrl}/customer`);

  // Another address begins again.
  await eve.getByRole("button", { name: "Another address" }).click();
  await expect(eve.getByLabel("Your email address")).toBeVisible();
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
    await page.getByRole("button", { name: "Another address" }).click();
    await page.getByLabel("Your email address").fill(email);
    await page.getByRole("button", { name: "Send me a code" }).click();
    await expect(page.getByRole("alert").filter({ hasText: "Please try again in an hour, or ask us for a ready link." })).toBeVisible();
    said.push(await read(page, email));
  }
  expect(said[0]).toBe(said[1]);
  await inIdentity((sql) => sql`DELETE FROM sign_in_codes`);
});

test("no mail service: a plain sentence for everybody, within ten seconds", async () => {
  test.setTimeout(90_000);
  mails.silent = true;
  const said: string[] = [];
  for (const email of [BEN, EVE]) {
    const page = await onLaptop();
    await page.goto(`${grid.webUrl}/account`);
    await page.getByLabel("Your email address").fill(email);
    const start = Date.now();
    await page.getByRole("button", { name: "Send me a code" }).click();
    await expect(page.getByRole("alert").filter({ hasText: "Please try again in a minute" })).toBeVisible({ timeout: 10_000 });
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

  const link = grid.web.run([process.execPath, "sign-in-link.cjs", BEN, "1", "/customer"]).trim();
  const other = await onLaptop();
  await openLink(other, link);
  await expect(other.getByTestId("customer-dashboard")).toBeVisible();
  expect((await session(other)).email).toBe(BEN);
});

test("no code, cookie or address is in the log", async () => {
  const log = [grid.identity, grid.web, grid.web2].map((s) => s.log(100_000)).join("\n");
  for (const { code } of mails.sent) expect(log).not.toMatch(new RegExp(`(?<![0-9a-f.])${code}(?![0-9a-f])`));
  expect(log).not.toContain(POD);
  expect(log).toContain("the address is not invited");
});
