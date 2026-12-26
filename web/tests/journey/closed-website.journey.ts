/**
 * An installation that is closed while it runs, as docs/RUNBOOKS.md says ("Closed
 * website"), and who gets in then: with the real services, the operator's own commands
 * and a real browser. The steps build on each other.
 */
import { spawnSync } from "node:child_process";
import { chmodSync, existsSync, mkdtempSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";

import { type Browser, type BrowserContext, expect, type Page, test } from "@playwright/test";
import postgres from "postgres";

import { type Installation, openLink, startInstallation } from "./services";

test.describe.configure({ mode: "serial" });

const run = Date.now().toString(36);
const STRANGER = `stranger.${run}@example.org`;
const ANN = `ann.${run}@example.org`;
const BEN = `ben.${run}@example.org`;
const AGENT = `agent.${run}@agents.example.org`; // no mailbox
const LINK = /http:\/\/localhost:\d+\/api\/auth\/callback\/nodemailer\?[^\s"<>]+/;
const CLOSED = { IOGRID_PRIVATE_BETA: "true" };

const tmp = mkdtempSync(path.join(tmpdir(), "closed-"));
let grid: Installation;
let browser: Browser;
let before: { page: Page; refreshToken: string };
let agent: Page;

test.beforeAll(async ({ browser: b }) => {
  test.setTimeout(300_000);
  browser = b;
  grid = await startInstallation([]);
  // Where the operator has the cluster, the test has the folder of the website.
  writeFileSync(path.join(tmp, "kubectl"), '#!/bin/sh\nprintf "%s " "$@" >> "$CALLS"\nwhile [ "$1" != -- ]; do shift; done\nshift\ncd "$SITE" && exec "$@"\n');
  chmodSync(path.join(tmp, "kubectl"), 0o755);
});
test.afterEach(async ({}, info) => {
  if (info.status !== info.expectedStatus) console.log(grid?.log());
});
test.afterAll(async () => {
  await grid?.stop();
  rmSync(tmp, { recursive: true, force: true });
});

const newPage = async (context?: BrowserContext) => (context ?? (await browser.newContext())).newPage();
const invited = (...args: string[]) => grid.identity.run([grid.identity.command.file, "invited", ...args], CLOSED);

/** What the operator types; the link is in the file. */
function readyLink(address: string, hours = "24", landing = "/customer", file = path.join(tmp, `${Math.random()}.txt`)) {
  const { cwd } = grid.web.command;
  const r = spawnSync(path.resolve(__dirname, "../../../scripts/sign-in-link.sh"), [address, hours, landing, file], {
    env: { ...grid.web.env, PATH: `${tmp}:${process.env.PATH}`, SITE: cwd, CALLS: path.join(tmp, "calls") },
    encoding: "utf8",
  });
  const link = existsSync(file) ? readFileSync(file, "utf8").trim() : undefined;
  return { code: r.status, said: r.stdout + r.stderr, link, file };
}

/** Asks for a link by mail on the page where somebody lands who opens /customer. */
async function askForLink(page: Page, email: string) {
  await page.goto(`${grid.webUrl}/customer`);
  if (page.url().includes("/beta")) await page.getByRole("link", { name: "I have an invitation: sign in" }).click();
  await page.getByLabel("Email").fill(email);
  await page.getByRole("button", { name: "Send magic link" }).click();
  await page.waitForURL(/verify-request/);
  await expect(page.getByRole("heading", { name: "Check your mail" })).toBeVisible();
  return page.locator("main").innerText();
}

const session = async (page: Page) => (await (await page.request.get(`${grid.webUrl}/api/auth/session`)).json())?.user;
const signedOut = async (page: Page) => {
  expect(await session(page)).toBeUndefined();
  const own = await page.request.post(`${grid.webUrl}/api/customer/workspaces/init`);
  expect(own.status(), await own.text()).toBe(401);
  // With a cookie from before, the layout of /customer leads away, and names itself.
  await page.goto(`${grid.webUrl}/customer/billing`);
  await expect(page).toHaveURL(/\/(account|beta)\?callbackUrl=%2Fcustomer(%2Fbilling)?$/);
  await expect(page.getByTestId("buy-tokens")).toHaveCount(0);
  for (const at of ["provider", "onboard", "customer"]) {
    await page.goto(`${grid.webUrl}/${at}`);
    await expect(page).toHaveURL(new RegExp(`/(account|beta)\\?callbackUrl=%2F${at}$`));
  }
  // The window of a phone stands outside of all three.
  const phone = `/phone/${"a".repeat(32)}?workspace=11111111-1111-4111-8111-111111111111`;
  await page.goto(`${grid.webUrl}${phone}`);
  await expect(page).toHaveURL((url) => ["/account", "/beta"].includes(url.pathname) && url.searchParams.get("callbackUrl") === phone);
  // Nor does he buy without the page, at the website or behind it.
  const [some] = await inside("identity", (sql) => sql`SELECT id FROM workspaces LIMIT 1`);
  const data = { id: crypto.randomUUID(), workspace_id: some!.id, units: 10 };
  for (const url of [grid.webUrl, grid.gateway.url]) {
    const order = await page.request.post(`${url}/api/v1/customer/billing/topups`, { data });
    expect(order.status(), `${url}: ${await order.text()}`).toBe(401);
  }
  expect(await inside("billing", (sql) => sql`SELECT 1 FROM topup WHERE id = ${data.id}`)).toHaveLength(0);
};
const mailsAfter = (n: number) => grid.mail.mails.slice(n).map((m) => m.to);

async function inside<T>(name: string, fn: (sql: postgres.Sql) => Promise<T>) {
  const sql = postgres(grid.db(name), { max: 1 });
  try {
    return await fn(sql);
  } finally {
    await sql.end();
  }
}
const workspacesOf = (email: string) =>
  inside("identity", (sql) => sql`SELECT w.id FROM workspaces w JOIN identifiers i ON i.user_id = w.owner_user_id WHERE i.email = ${email}`);

/** The mail link of identity-svc, which the internet reaches without the website. */
async function atTheApi(route: string, body: unknown) {
  const res = await fetch(`${grid.identity.url}/v1/auth/${route}`, {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify(body),
  });
  return { status: res.status, body: await res.json().catch(() => null) };
}

test("before: everybody signs in, and a link in a mail survives the programs that read it", async () => {
  const page = await newPage();
  await askForLink(page, STRANGER);
  const link = await grid.link(STRANGER, LINK);
  for (const method of ["HEAD", "GET", "GET"]) expect((await fetch(link, { method, redirect: "manual" })).status).toBe(200);
  await openLink(page, link);
  await expect(page.getByTestId("customer-dashboard")).toBeVisible();

  const n = grid.mail.mails.length;
  await atTheApi("magic-link/request", { email: STRANGER });
  const token = await grid.link(STRANGER, /(?<=[?&]token=)[^&\s"<>]+/, n);
  const { body } = await atTheApi("magic-link/complete", { token });
  before = { page, refreshToken: body.refresh_token };
});

test("closing it: identity-svc, the list, then the website", async () => {
  await grid.identity.stop();
  await grid.identity.start(CLOSED);
  expect(invited("add", ANN.toUpperCase(), BEN, AGENT).split("\n").filter(Boolean)).toHaveLength(3);
  expect(invited("list").trim().split("\n")).toEqual([ANN, BEN, AGENT]);
  for (const web of [grid.web, grid.web2]) {
    await web.stop();
    await web.start(CLOSED);
  }
  // Who is in and not on the list is out, at both doors.
  await signedOut(before.page);
  expect((await atTheApi("refresh", { refresh_token: before.refreshToken })).status).toBe(401);
});

test("a stranger and an invited person read the same, and only one of them gets a mail", async () => {
  const [stranger, ann] = [await newPage(), await newPage()];
  const n = grid.mail.mails.length;
  const read = await askForLink(stranger, STRANGER);
  expect(await askForLink(ann, ANN)).toBe(read);
  const link = await grid.link(ANN, LINK, n);

  // Everything that is not her address, at both doors. Each gets the answer of everybody.
  const [name, domain] = ANN.split("@");
  for (const address of [`${name}+x@${domain}`, `${name}@sub.${domain}`, `${name!.replace("a", "\u0430")}@${domain}`]) {
    // A browser sends no address with a letter outside ASCII before the @.
    if (/^[\x20-\x7e]+$/.test(address)) expect(await askForLink(stranger, address)).toBe(read);
    expect((await atTheApi("magic-link/request", { email: address })).status).toBe(200);
  }
  expect((await atTheApi("magic-link/request", { email: STRANGER })).status).toBe(200);
  await stranger.waitForTimeout(2_000);
  expect(mailsAfter(n)).toEqual([ANN]);

  await openLink(ann, link);
  await expect(ann.getByTestId("customer-dashboard")).toBeVisible();
  expect((await session(ann)).email).toBe(ANN);
});

test("a ready link signs an agent in, once, with a workspace, whatever has loaded it before", async () => {
  const made = readyLink(AGENT, "24", "/customer/api-keys?from=link");
  expect(made.code, made.said).toBe(0);
  expect(statSync(made.file).mode & 0o777).toBe(0o600);
  const token = new URL(made.link!).searchParams.get("token")!;
  expect(token).toMatch(/^[0-9a-f]{64}$/);
  expect(made.said).not.toContain(token);
  expect(readFileSync(path.join(tmp, "calls"), "utf8")).toContain("-n iogrid exec deploy/web -c web -- node sign-in-link.cjs");

  // A scanner, a preview, and the button of somebody else's website.
  const others: [string, Record<string, string>][] = [
    ["HEAD", {}],
    ["GET", {}],
    ["GET", { "sec-fetch-site": "none" }],
    ["POST", { "sec-fetch-site": "cross-site" }],
    ["POST", { "sec-fetch-site": "same-site" }],
    ["POST", { origin: "https://other.example" }],
    ["POST", { origin: "null" }],
  ];
  for (const [method, headers] of others) {
    const res = await fetch(made.link!, { method, headers, redirect: "manual" });
    expect(res.status, `${method} ${JSON.stringify(headers)}`).toBe(200);
    expect(res.headers.getSetCookie().join()).not.toContain("session-token");
  }

  // Two browsers have it open. In the first the answer takes a while, and he presses again.
  agent = await newPage();
  const other = await newPage();
  for (const page of [agent, other]) {
    await page.goto(made.link!);
    await expect(page.locator("strong")).toHaveText(AGENT);
  }
  let posts = 0;
  await agent.route(/\/callback\/nodemailer/, async (route) => {
    posts++;
    const response = await route.fetch({ maxRedirects: 0 });
    await agent.waitForTimeout(1_000);
    await route.fulfill({ response }).catch(() => {}); // a second press has taken its place
  });
  await agent.getByRole("button", { name: "Sign in" }).evaluate((button: HTMLElement) => {
    button.click();
    setTimeout(() => button.click(), 300);
  });
  await expect(agent).toHaveURL(`${grid.webUrl}/customer/api-keys?from=link`);
  expect(posts).toBe(1);
  await agent.unrouteAll();
  await agent.getByLabel("Label").fill("a key");
  await agent.getByRole("button", { name: "Create key" }).click();
  await expect(agent.getByTestId("api-keys-list")).toContainText("a key");
  expect(await workspacesOf(AGENT)).toHaveLength(1);

  await other.getByRole("button", { name: "Sign in" }).click();
  await expect(other.getByText("already used or is too old")).toBeVisible();
  await signedOut(other);
});

test("who is invited buys tokens, with nothing but the ready link", async () => {
  await agent.goto(`${grid.webUrl}/customer/billing`);
  await agent.getByLabel(/How many GRID/).fill("10");
  await agent.keyboard.press("Enter");
  await agent.waitForURL(`${grid.ping.url}/pay/*`);
  await agent.getByRole("button", { name: "Pay", exact: true }).click();
  await expect(agent.getByTestId("returned")).toContainText("10 GRID were added");
  await expect(agent.getByTestId("available")).toHaveText("10 GRID");
  expect(await inside("billing", (sql) => sql`SELECT workspace_id FROM topup`)).toEqual(
    (await workspacesOf(AGENT)).map(({ id }) => ({ workspace_id: id })),
  );

  // He paid on another device. Nobody is signed in there, and the page is not the one for strangers.
  const elsewhere = await (await browser.newContext()).newPage();
  await elsewhere.goto(agent.url());
  await expect(elsewhere).toHaveURL(/\/payment\?callbackUrl=/);
  await expect(elsewhere.getByRole("heading", { name: "Thank you." })).toBeVisible();
  await expect(elsewhere.getByText("10 GRID are in your balance.")).toBeVisible();
  await elsewhere.locator("main").getByRole("link", { name: "Sign in" }).click();
  await expect(elsewhere).toHaveURL(/\/account\?callbackUrl=/);
  await expect(elsewhere.getByLabel("Email")).toBeVisible();
  await elsewhere.context().close();
});

test("he signs out at once, and the page says so", async () => {
  const page = await (await browser.newContext({ storageState: await agent.context().storageState() })).newPage();
  await page.goto(`${grid.webUrl}/customer/billing`);
  await page.getByTestId("persona-switcher-trigger").click();
  await expect(page.getByText(AGENT)).toBeVisible();
  await page.getByRole("menuitem", { name: "Sign out", exact: true }).click();
  await expect(page.getByRole("heading", { name: "You are signed out." })).toBeVisible();
  await expect(page).toHaveURL(/\/signed-out$/);
  expect(await session(page)).toBeUndefined();
  await page.locator("main").getByRole("link", { name: "Sign in again" }).click();
  await expect(page).toHaveURL(/\/account$/);
  await expect(page.getByLabel("Email")).toBeVisible();
  await page.context().close();
});

test("two browsers at the same moment: one gets in, and there is one workspace", async () => {
  const { link } = readyLink(BEN);
  const answers = await Promise.all([1, 2, 3, 4].map(() => fetch(link!, { method: "POST", redirect: "manual" })));
  const got = answers.map((a) => a.headers.getSetCookie().some((c) => /session-token=[^;]{20}/.test(c)));
  expect(got.filter(Boolean)).toHaveLength(1);
  expect(await workspacesOf(BEN)).toHaveLength(1);
});

test("a link leads to no other website, and there is none for a stranger, or into an old file", async () => {
  const { link, file } = readyLink(BEN);
  const elsewhere = new URL(link!);
  elsewhere.searchParams.set("callbackUrl", "https://other.example/");
  const page = await newPage();
  // Another address in front of the real one: the page names the person who gets signed in.
  await page.goto(elsewhere.href.replace("?", `?email=${encodeURIComponent(ANN)}&`));
  await expect(page.locator("strong")).toHaveText(BEN);
  const pressed = page.waitForRequest((r) => r.method() === "POST" && r.url() === elsewhere.href);
  const landed = page.waitForRequest((r) => r.isNavigationRequest() && !r.url().includes("/api/auth/"));
  await openLink(page, elsewhere.href);
  expect(new URL(page.url()).origin).toBe(grid.webUrl);
  // The button names this website, and the page after it does not get the link.
  expect(await (await pressed).allHeaders()).toMatchObject({ origin: grid.webUrl, referer: `${grid.webUrl}/` });
  expect((await (await landed).allHeaders()).referer ?? "").not.toContain("token");
  expect(await page.evaluate(() => document.referrer)).not.toContain("token");
  expect((await session(page)).email).toBe(BEN);

  expect(readyLink(BEN, "1", "/customer", file)).toMatchObject({ code: 1, link });
  for (const [address, hours, landing] of [[STRANGER, "1", "/customer"], [BEN, "169", "/customer"], [BEN, "1", "//other.example/"]]) {
    const none = readyLink(address!, hours, landing);
    expect(none.code, none.said).toBe(1);
    expect(existsSync(none.file)).toBe(false);
  }

  const old = readyLink(BEN).link!;
  await inside("web", (sql) => sql`UPDATE "verificationToken" SET expires = now() - interval '1 second'`);
  const late = await newPage();
  await openLink(late, old);
  await expect(late.getByText("already used or is too old")).toBeVisible();
  await signedOut(late);
});

test("who is taken off the list is out within a minute, and a link from before does not help", async () => {
  test.setTimeout(120_000);
  const { link } = readyLink(AGENT, "168");
  expect((await session(agent)).email).toBe(AGENT);

  // A restart of identity-svc signs nobody out.
  await grid.identity.stop();
  expect((await session(agent)).email).toBe(AGENT);
  await grid.identity.start(CLOSED);

  invited("remove", AGENT);
  await expect.poll(() => session(agent), { timeout: 60_000, intervals: [2_000] }).toBeUndefined();
  await signedOut(agent);

  await openLink(agent, link!);
  await expect(agent.getByText("Use the address of your invitation")).toBeVisible();
  await signedOut(agent);
});

test("the website stays shut when the switch of identity-svc was forgotten", async () => {
  await grid.identity.stop();
  await grid.identity.start();
  const page = await newPage();
  const n = grid.mail.mails.length;
  await askForLink(page, STRANGER);
  await openLink(page, await grid.link(STRANGER, LINK, n));
  await signedOut(page);
});
