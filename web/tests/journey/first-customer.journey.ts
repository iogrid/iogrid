/**
 * The way of a new customer and of an administrator, on empty databases, with
 * the real services and a real browser. The steps build on each other.
 */
import { execFileSync } from "node:child_process";
import { generateKeyPairSync, sign } from "node:crypto";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";

import AxeBuilder from "@axe-core/playwright";
import {
  type Browser,
  type BrowserContext,
  type BrowserContextOptions,
  expect,
  type Locator,
  type Page,
  test,
} from "@playwright/test";
import postgres from "postgres";

import { encodeSignature as base58 } from "../../src/lib/solana/siws";
import { startNotices } from "./notices";
import { type Installation, LINKS_AN_HOUR, openLink, startInstallation } from "./services";
import { followsTheDevice } from "../look";

test.describe.configure({ mode: "serial" });

// Valkey still has the counts of a run before this one, so everybody is new.
const run = Date.now().toString(36);
const FIRST = `first.customer.${run}@example.org`;
const SECOND = `second.${run}@example.org`;
const AT_THE_API = `from.the.api.${run}@example.org`;
const OTHER_ADDRESS = `first.elsewhere.${run}@example.org`;
const WITH_PING = `with.ping.${run}@example.org`;
const SENDS = `sends.${run}@example.org`;
const HAS_A_MAC = `has.a.mac.${run}@example.org`;
const HAS_TWO_MACS = `has.two.macs.${run}@example.org`;
const ADMINISTRATOR = `administrator.${run}@example.org`;
const FORMER_ADMINISTRATOR = `former.administrator.${run}@example.org`;

const WEB_LINK = /http:\/\/localhost:\d+\/api\/auth\/callback\/nodemailer\?[^\s"<>]+/;

const POD = "the.token-of.this_pod";

const tmp = mkdtempSync(path.join(tmpdir(), "customer-"));
let grid: Installation;
/** The notification service. It is there from the first purchase on, and with it codes take the place of the links. */
let notices: Awaited<ReturnType<typeof startNotices>> | undefined;
let browser: Browser;
let first: Person;
let second: Person;

type Person = { page: Page; id: string; workspace: string; key: string };

const newContext = async (options?: BrowserContextOptions) => {
  const context = await browser.newContext(options);
  await followsTheDevice(context);
  return context;
};

test.beforeAll(async ({ browser: b }) => {
  test.setTimeout(300_000);
  browser = b;
  grid = await startInstallation([ADMINISTRATOR, FORMER_ADMINISTRATOR]);
});
test.afterEach(async ({}, info) => {
  if (info.status !== info.expectedStatus) console.log(grid?.log());
});
test.afterAll(async () => {
  await grid?.stop();
  notices?.close();
  rmSync(tmp, { recursive: true, force: true });
});

/** The website and the admin app have a door each. */
const atAdmin = (page: Page) => page.url().startsWith(grid.adminUrl);

async function fillIn(page: Page, email: string) {
  await page.getByLabel("Your mail address").fill(email);
  await page.getByRole("button", { name: "Send me the link" }).click();
}

/** Asks for a link on the sign-in page and returns it from the mail. */
async function askForLink(page: Page, url: string, email: string) {
  const before = grid.mail.mails.length;
  await page.goto(url);
  await expect(page).toHaveURL(atAdmin(page) ? /\/account\?callbackUrl=/ : /\/in\?to=/);
  await fillIn(page, email);
  await page.waitForURL(atAdmin(page) ? /verify-request/ : /\/in\?.*type=email/);
  return grid.link(email, WEB_LINK, before);
}

/** Asks for a code on the sign-in page and types it in. */
async function comeWithCode(page: Page, url: string, email: string) {
  const before = notices!.sent.length;
  await page.goto(url);
  await page.getByLabel("Your mail address").fill(email);
  await page.getByRole("button", { name: "Send me the code" }).click();
  const field = page.getByLabel("Six digits from the mail");
  await field.fill(await notices!.code(email, before)); // on the website the last figure sends it
  if (atAdmin(page)) await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(field).toHaveCount(0);
}

/** The request of a page, with the cookies of the browser. */
function ask(page: Page, method: string, path: string, body?: unknown) {
  return page.evaluate(
    async ([method, path, body]) => {
      const res = await fetch(path!, {
        method,
        headers: { "content-type": "application/json" },
        body,
      });
      return { status: res.status, body: await res.json().catch(() => null) };
    },
    [method, path, body === undefined ? undefined : JSON.stringify(body)],
  );
}

/** Another status than this one is an error with the answer's own words. */
function hasStatus(status: number, answer: { status: number; body: unknown }, what = "") {
  expect(answer.status, `${what} ${JSON.stringify(answer.body)}`.trim()).toBe(status);
}

const userId = async (page: Page): Promise<string> =>
  (await ask(page, "GET", "/api/auth/session")).body?.user?.id;

const workspace = async (page: Page): Promise<string> => {
  const res = await ask(page, "POST", "/api/customer/workspaces/init");
  hasStatus(200, res);
  return res.body.workspace_id;
};

/** Reads or writes the database of a service. */
async function inside<T>(name: string, fn: (sql: postgres.Sql) => Promise<T>) {
  const sql = postgres(grid.db(name), { max: 1 });
  try {
    return await fn(sql);
  } finally {
    await sql.end();
  }
}

/** A customer's own program. */
function curl(url: string, key: string) {
  const out = execFileSync(
    "curl",
    ["-sS", "-w", "\n%{http_code}", "-H", `Authorization: Bearer ${key}`, url],
    { encoding: "utf8" },
  );
  const at = out.lastIndexOf("\n");
  return { status: Number(out.slice(at + 1)), body: out.slice(0, at) };
}
const sessionsOf = (workspace: string) =>
  `${grid.vpn.url}/v1/vpn/customers/${workspace}/sessions`;

const keysPage = (workspace?: string) =>
  `${grid.webUrl}/builds${workspace ? `?workspace=${workspace}` : ""}`;

async function createKey(page: Page, label: string) {
  await page.goto(keysPage());
  await page.getByLabel("What is the new key for?").fill(label);
  // The wide one. A click that comes before the page listens changes nothing.
  await expect(() => page.getByRole("radio", { name: /the AI/i }).check({ force: true, timeout: 2_000 })).toPass();
  await page.getByRole("button", { name: "Make a key" }).click();
  const key = await page.getByRole("group", { name: `The key “${label}”` }).locator(".linkbox > span").innerText();
  expect(key).not.toBe("");
  await expect(page.getByTestId("api-keys-list")).toContainText(label);
  return key;
}

/** From the page that needs a sign-in to the dashboard, with a mail between. */
async function signIn(context: BrowserContext, email: string) {
  const page = await context.newPage();
  if (notices) await comeWithCode(page, `${grid.webUrl}/home`, email);
  else await openLink(page, await askForLink(page, `${grid.webUrl}/home`, email));
  await expect(page).toHaveURL(`${grid.webUrl}/home`);
  await expect(page.getByTestId("balance")).toBeVisible();
  await expect(page.getByText("Couldn't load")).toHaveCount(0);
  return page;
}

/**
 * Another tab asks for the page of the account. The answer is ready when this
 * returns, and arrives in the browser when the returned function is called.
 */
async function slowAccountPage(context: BrowserContext, email: string) {
  const page = await context.newPage();
  let ready!: (arrive: () => Promise<void>) => void;
  const answer = new Promise<() => Promise<void>>((done) => (ready = done));
  await page.route("**/account", async (route) => {
    const response = await route.fetch();
    ready(() => route.fulfill({ response }));
  });
  const loaded = page.goto(`${grid.webUrl}/account`);
  const arrive = await answer;
  return async () => {
    await arrive();
    await loaded;
    await expect(page.getByText(email)).toBeVisible();
    await page.close();
  };
}

test("a new person signs in, gets a workspace and uses an API key", async () => {
  const context = await newContext();
  // The sign-in makes the workspace. The dashboard would make one too, so they
  // are counted before its question goes on to the server.
  const made: number[] = [];
  await context.route("**/api/customer/workspaces/init", async (route) => {
    const [{ n }] = await inside("identity", (sql) =>
      sql<[{ n: number }]>`
        SELECT count(*)::int AS n FROM workspaces w
          JOIN identifiers i ON i.user_id = w.owner_user_id
         WHERE i.email = ${FIRST}`,
    );
    made.push(n);
    await route.continue();
  });
  const page = await signIn(context, FIRST);
  expect(made[0], "workspaces after the sign-in").toBe(1);
  await context.unrouteAll();
  const id = await userId(page);
  const ws = await workspace(page);
  const key = await createKey(page, "the first key");
  // Nobody has to let a workspace buy: it does so from its first minute.
  expect((await ask(page, "GET", `/api/v1/customer/billing/topups?workspace_id=${ws}`)).body).toMatchObject({ sells: true, min_units: 10, max_units: 1000 });
  first = { page, id, workspace: ws, key };

  hasStatus(200, curl(sessionsOf(ws), key));
  hasStatus(401, curl(sessionsOf(ws), `${key}x`));
});

test("a second person in the same browser sees nothing of the first", async () => {
  const { page } = first;
  await page.goto(`${grid.webUrl}/account`);
  const arrive = await slowAccountPage(page.context(), FIRST);
  await page.getByRole("button", { name: "Sign out" }).first().click();
  await expect(page).toHaveURL(`${grid.webUrl}/`);
  await arrive(); // the sign-out holds: the next page asks for a sign-in

  const own = await signIn(page.context(), SECOND);
  await own.goto(keysPage());
  await expect(own.getByText("No key yet")).toBeVisible();
  await own.goto(keysPage(first.workspace));
  await expect(own.getByText("This workspace is not one of yours")).toBeVisible();
  const ws = await workspace(own);
  expect(ws).not.toBe(first.workspace);
  expect(await userId(own)).not.toBe(first.id);
  second = {
    page: own,
    id: await userId(own),
    workspace: ws,
    key: await createKey(own, "the second key"),
  };

  const theirs = `workspace_id=${first.workspace}`;
  for (const [method, path, body] of [
    ["GET", `/api/v1/customer/api-keys?${theirs}`],
    ["POST", "/api/v1/customer/api-keys", { workspace_id: first.workspace, label: "x" }],
    ["GET", `/api/v1/customer/workloads?${theirs}`],
    ["GET", `/api/v1/customer/usage?${theirs}`],
    ["GET", `/api/v1/customer/billing/topups?${theirs}`],
    ["POST", "/api/v1/customer/billing/topups", { id: crypto.randomUUID(), workspace_id: first.workspace, units: 10 }],
  ] as const) {
    const res = await ask(own, method, path, body);
    hasStatus(403, res, `${method} ${path}`);
  }
  hasStatus(403, curl(sessionsOf(first.workspace), second.key));
});

test("the first person comes back as the same user, whatever the capitals", async () => {
  const page = await signIn(await newContext(), FIRST.toUpperCase());
  expect(await userId(page)).toBe(first.id);
  expect(await workspace(page)).toBe(first.workspace);
  await page.goto(keysPage());
  await expect(page.getByTestId("api-keys-list")).toContainText("the first key");
  first.page = page;
});

test("a person is the same user at the API and on the website", async () => {
  async function signInAtTheApi(email: string) {
    const post = async (path: string, body: unknown) => {
      const res = await fetch(`${grid.identity.url}/v1/auth/magic-link/${path}`, {
        method: "POST",
        headers: { "content-type": "application/json" },
        body: JSON.stringify(body),
      });
      if (!res.ok) throw new Error(`${path}: ${res.status} ${await res.text()}`);
      return res.json();
    };
    const before = grid.mail.mails.length;
    await post("request", { email, return_to: grid.webUrl });
    const token = await grid.link(email, /(?<=[?&]token=)[^&\s"<>]+/, before);
    const { access_token } = await post("complete", { token });
    const claims = JSON.parse(
      Buffer.from(access_token.split(".")[1], "base64url").toString(),
    );
    return { id: claims.sub as string, access_token };
  }

  const known = await signInAtTheApi(FIRST);
  expect(known.id).toBe(first.id);
  const keys = curl(
    `${grid.gateway.url}/api/v1/customer/api-keys?workspace_id=${first.workspace}`,
    known.access_token,
  );
  hasStatus(200, keys);
  expect(keys.body).toContain("the first key");

  const fresh = await signInAtTheApi(AT_THE_API);
  const page = await signIn(await newContext(), AT_THE_API);
  expect(await userId(page)).toBe(fresh.id);
});

// Chromium makes xn-- of the letters, for a person who has the letters there.
// Firefox sends the letters, which only a program can do here.
test("a domain with letters outside ASCII is one person, as every browser sends it", async () => {
  const letters = `kate.${run}@b\u00fccher.example`;
  const asDNS = `kate.${run}@xn--bcher-kva.example`;
  const page = await (await newContext()).newPage();
  const before = grid.mail.mails.length;
  await page.goto(`${grid.webUrl}/home`);
  await page.getByLabel("Your mail address").pressSequentially(letters);
  expect(await page.getByLabel("Your mail address").inputValue()).toBe(asDNS);
  await page.getByRole("button", { name: "Send me the link" }).click();
  await page.waitForURL(/\/in\?.*type=email/);
  await expect(page.getByRole("heading", { name: "Look in your mail." })).toBeVisible();
  await openLink(page, await grid.link(asDNS, WEB_LINK, before));
  await expect(page.getByTestId("balance")).toBeVisible();
  const id = await userId(page);

  const again = grid.mail.mails.length;
  expect(await askAsAProgram(grid.web.url, letters)).toBe(200);
  const other = await (await newContext()).newPage();
  await openLink(other, await grid.link(asDNS, WEB_LINK, again));
  await other.goto(`${grid.webUrl}/home`);
  await expect(other.getByTestId("balance")).toBeVisible();
  expect(await userId(other)).toBe(id);
  expect(await workspace(other)).toBe(await workspace(page));
  const kept = await inside("identity", (sql) => sql`SELECT email::text FROM identifiers WHERE user_id = ${id}`);
  expect(kept.map((k) => k.email)).toEqual([letters]);
});

test("a sign-in says what is wrong, and the link works later", async () => {
  const page = await (await newContext()).newPage();
  // Mails that the mail server refuses do not count, however many there were.
  grid.mail.full = true;
  for (let i = 0; i < LINKS_AN_HOUR + 2; i++) {
    expect(await askAsAProgram(grid.web.url, FIRST)).toBe(200);
    await expect.poll(() => grid.web.log(4_000).split("a sign-in link was not sent").length).toBe(i + 2);
  }
  grid.mail.full = false;

  const link = await askForLink(page, `${grid.webUrl}/home`, FIRST);
  await grid.identity.stop();
  // Nobody could sign in with another link now, so there is none.
  const mails = grid.mail.mails.length;
  await page.goto(`${grid.webUrl}/home`);
  await fillIn(page, FIRST);
  await expect(page.getByText("could not send you a sign-in link")).toBeVisible();
  expect(grid.mail.mails).toHaveLength(mails);
  await openLink(page, link);
  await expect(page.getByText("The sign-in did not work")).toBeVisible();
  expect(await userId(page)).toBeUndefined();

  await grid.identity.start();
  await openLink(page, link);
  await expect(page.getByTestId("balance")).toBeVisible();
  expect(await userId(page)).toBe(first.id);

  // Once only.
  await page.context().clearCookies();
  await openLink(page, link);
  await expect(page.getByText("already used or is too old")).toBeVisible();
});

test("the scripts for a person with two users join them", async () => {
  const page = await signIn(await newContext(), OTHER_ADDRESS);
  const from = await userId(page);
  const theirs = await workspace(page);
  await createKey(page, "a key of the other user");

  await inside("providers", async (sql) => {
    await sql`INSERT INTO providers (owner_user_id, display_name, is_primary)
              VALUES (${from}, 'a machine', true), (${first.id}, 'another machine', true)`;
  });
  await inside("billing", async (sql) => {
    await sql`INSERT INTO payout_methods (user_id, kind) VALUES (${from}, 'FREE_VPN')`;
  });

  for (const name of ["identity", "providers", "billing", "workloads"]) {
    const script = path.resolve(__dirname, `../../../scripts/join-users/${name}.sql`);
    // The second time nothing is left to do.
    for (let run = 0; run < 2; run++) {
      execFileSync(
        "psql",
        [grid.db(name), "-qX", "-v", `from=${from}`, "-v", `to=${first.id}`, "-f", script],
        { stdio: "pipe" },
      );
    }
  }

  const again = await signIn(await newContext(), OTHER_ADDRESS);
  expect(await userId(again)).toBe(first.id);
  expect(await workspace(again)).toBe(first.workspace);

  // What each of the two had is on the pages: one workspace after the other.
  const list = again.getByTestId("api-keys-list");
  await again.goto(keysPage());
  await expect(list).toContainText("the first key");
  await again
    .getByRole("navigation", { name: "Workspace" })
    .getByRole("link", { name: OTHER_ADDRESS })
    .click();
  await expect(again).toHaveURL(keysPage(theirs));
  await expect(list).toContainText("a key of the other user");
  await expect(list).not.toContainText("the first key");
  await again.getByRole("link", { name: "io Grid home" }).click();
  await expect(again.getByTestId("balance")).toBeVisible();
  await expect(again).toHaveURL(`${grid.webUrl}/home?workspace=${theirs}`);

  // The choice is in the address, and stays there when a sign-in comes between.
  const linked = await (await newContext()).newPage();
  await openLink(linked, await askForLink(linked, keysPage(theirs), FIRST));
  await expect(linked).toHaveURL(keysPage(theirs));
  await expect(linked.getByTestId("api-keys-list")).toContainText("a key of the other user");

  const machines = await inside("providers", (sql) =>
    sql`SELECT display_name, is_primary FROM providers
         WHERE owner_user_id = ${first.id} ORDER BY display_name`,
  );
  expect(machines.map((m) => [m.display_name, m.is_primary])).toEqual([
    ["a machine", false],
    ["another machine", true],
  ]);
  const paid = await inside("billing", (sql) =>
    sql`SELECT kind FROM payout_methods WHERE user_id = ${first.id}`,
  );
  expect(paid.map((p) => p.kind)).toEqual(["FREE_VPN"]);
});

/** Asks for a link as a program does it, and returns the status. It waits so many ms. */
async function askAsAProgram(url: string, email: string, patience = 60_000) {
  const csrf = await fetch(`${url}/api/auth/csrf`);
  const { csrfToken } = (await csrf.json()) as { csrfToken: string };
  const res = await fetch(`${url}/api/auth/signin/nodemailer`, {
    method: "POST",
    headers: {
      cookie: csrf.headers.getSetCookie().map((c) => c.split(";")[0]).join("; "),
      "x-auth-return-redirect": "1",
    },
    body: new URLSearchParams({ email, csrfToken, callbackUrl: grid.webUrl }),
    signal: AbortSignal.timeout(patience),
  });
  return res.status;
}

/** So many times the same, one after the other. */
const times = <T,>(n: number, value: T): T[] => Array.from({ length: n }, () => value);

const [NAME, DOMAIN] = ADMINISTRATOR.split("@");
/** The mails to this address, however it is written, or to all with a tag. */
const mailsTo = (tag: "" | "+" = "") =>
  grid.mail.mails.filter((m) => m.to.toLowerCase().startsWith(`${NAME}${tag || "@"}`)).length;

test("an address gets so many links an hour at each door, and none uses up another's", async () => {
  const atTheApi = async (email: string) => {
    const res = await fetch(`${grid.identity.url}/v1/auth/magic-link/request`, {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ email, return_to: grid.webUrl }),
    });
    return res.status;
  };
  // The API first, until it says no: then the website still gives all of its own.
  // Its two replicas have one count. Other spellings of the mailbox come before the
  // address itself, share one count, and use up nothing of it.
  const others = Array.from({ length: LINKS_AN_HOUR + 4 }, (_, i) => `${NAME}+${i}@${DOMAIN}`);
  const same = [ADMINISTRATOR, ADMINISTRATOR.toUpperCase()].flatMap((address) => times(LINKS_AN_HOUR, address));
  const atTheWebsite = (email: string, i: number) => askAsAProgram((i % 2 ? grid.web : grid.web2).url, email);
  for (const [i, way] of [atTheApi, atTheWebsite].entries()) {
    expect(await Promise.all(others.map(way))).toEqual(times(others.length, 200));
    await expect.poll(() => mailsTo("+")).toBe((i + 1) * LINKS_AN_HOUR);
    const answers = await Promise.all(same.map(way));
    expect(answers.toSorted()).toEqual([...times(LINKS_AN_HOUR, 200), ...times(LINKS_AN_HOUR, 429)]);
    await expect.poll(() => mailsTo()).toBe((i + 1) * LINKS_AN_HOUR);
  }

  // A person reads why, each time anew, and can go on with another address.
  const page = await (await newContext()).newPage();
  await page.goto(`${grid.webUrl}/home`);
  const alert = page.getByRole("alert").filter({ hasText: "Too many sign-in links" });
  await fillIn(page, ADMINISTRATOR);
  await expect(alert).toBeVisible();
  await alert.evaluate((element) => element.setAttribute("data-read", ""));
  await fillIn(page, ADMINISTRATOR);
  await expect(alert).not.toHaveAttribute("data-read");
  expect([mailsTo(), mailsTo("+")]).toEqual([2 * LINKS_AN_HOUR, 2 * LINKS_AN_HOUR]);
  await fillIn(page, OTHER_ADDRESS);
  await page.waitForURL(/\/in\?.*type=email/);
});

test("a person who does not wait for the answer gets the mail, and one count for it", async () => {
  const email = `no.time.${run}@example.org`;
  const mails = () => grid.mail.mails.filter((m) => m.to === email).length;
  // Nobody can write a link down, so there is no answer before they have gone.
  await inside("web", (sql) =>
    sql.begin(async (tx) => {
      await tx`LOCK TABLE "verificationToken"`;
      const goesAway = () => askAsAProgram(grid.webUrl, email, 1_000).catch(() => "gone");
      const answers = await Promise.all(times(LINKS_AN_HOUR, goesAway).map((go) => go()));
      expect(answers).toEqual(times(LINKS_AN_HOUR, "gone"));
    }),
  );
  await expect.poll(mails).toBe(LINKS_AN_HOUR);
  expect(await askAsAProgram(grid.webUrl, email)).toBe(429);
});

// The website has just used up the links of this address. The console has its own.
test("an administrator on the list signs in to admin, nobody else", async () => {
  const page = await (await newContext()).newPage();
  await page.goto(await askForLink(page, `${grid.adminUrl}/providers`, ADMINISTRATOR));
  await expect(page).toHaveURL(`${grid.adminUrl}/people/macs`); // an old address leads on
  await expect(page.getByTestId("mac").filter({ hasText: "another machine" })).toBeVisible();
  const { body } = await ask(page, "POST", "/api/v1/admin/providers/list", {});
  const machine = body.providers[0].id.value;
  await page.getByTestId("mac").locator(`a.btn[href$="${machine}"]`).click();
  await expect(page).toHaveURL(`${grid.adminUrl}/people/macs/${machine}`);
  await expect(page.getByRole("region", { name: "What it does" }).getByRole("status")).toHaveAttribute("data-status", "open");
  await page.goto(`${grid.adminUrl}/abuse`);
  await expect(page.getByText("ports.default")).toBeVisible();

  // A person is found by the address, which stands in no address of ours, and gets GRID.
  await page.getByRole("link", { name: "People", exact: true }).click();
  await page.getByRole("searchbox").fill(FIRST);
  await page.getByRole("button", { name: "Find", exact: true }).click();
  await page.getByRole("status").getByRole("link", { name: "Open" }).click();
  await expect(page).toHaveURL(`${grid.adminUrl}/people/person?u=${first.id}&b=${first.workspace}`);
  await expect(page.getByRole("heading", { level: 1 })).toHaveText(FIRST);
  const give = page.getByRole("form", { name: "Give GRID" });
  await give.getByLabel("How many GRID").fill("12.5");
  await give.getByLabel("Why, for our record").fill("a trial");
  await give.getByRole("button").click();
  await expect(page.getByTestId("balance")).toHaveText("12.5 GRID");
  await page.goto(`${grid.adminUrl}/credit`);
  await expect(page.getByRole("region", { name: "Balances" })).toContainText("12.5 GRID");
  const entries = await inside("billing", (sql) => sql`SELECT available, who, why FROM credit_entry`);
  expect([...entries]).toEqual([{ available: "12500000000", who: await userId(page), why: "a trial" }]);

  await inside("billing", async (sql) => {
    await sql`INSERT INTO alarm (kind, reference, text) VALUES ('test', '1', 'Something to look at.')`;
  });
  await page.goto(grid.adminUrl);
  const alarms = page.getByRole("region", { name: "Before people notice" });
  await expect(alarms.getByTestId("alarm")).toContainText("Something to look at.");
  await alarms.getByRole("button", { name: "Close" }).click();
  await expect(alarms.getByRole("status")).toContainText("Closed");
  await expect(alarms.getByTestId("alarm")).toHaveCount(0);
  await page.reload();
  await expect(alarms).toContainText("No alarm, and no money that waits.");

  // Whoever asks is invited once, however often the button is pressed, and nobody else is.
  const asks = ["one", "two", "three"].map((name) => `${name}.${run}@example.org`);
  await inside("identity", async (sql) => {
    for (const address of asks) await sql`INSERT INTO wishes (address, what, wants) VALUES (${address}, 'invitation', 'mac')`;
  });
  await page.reload();
  const middle = page.getByRole("region", { name: "They ask to come in" }).getByRole("listitem").nth(1);
  const address = (await middle.locator("b").first().innerText()).trim();
  const button = middle.getByRole("button", { name: `Invite ${address}` });
  await button.click({ trial: true }); // scrolls there, and waits until it takes a press
  const { x, y, width, height } = (await button.boundingBox())!;
  await page.mouse.click(x + width / 2, y + height / 2);
  await page.waitForTimeout(400);
  await page.mouse.click(x + width / 2, y + height / 2);
  await expect(middle.getByRole("status")).toContainText(`${address} Can sign in now.`);
  const list = await inside("identity", (sql) => sql`SELECT address FROM invited_addresses WHERE address = ANY(${asks})`);
  expect(list.map((row) => row.address)).toEqual([address]);

  // Somebody else sees the same page and gets no mail. Without identity-svc nobody
  // counts, so an administrator gets none either.
  const stranger = await (await newContext()).newPage();
  const before = grid.mail.mails.length;
  await stranger.goto(`${grid.adminUrl}/providers`);
  await fillIn(stranger, SECOND);
  await stranger.waitForURL(/verify-request/);
  await grid.identity.stop();
  await stranger.goto(`${grid.adminUrl}/providers`);
  await fillIn(stranger, FORMER_ADMINISTRATOR);
  await expect(stranger.getByText("could not send you a sign-in link")).toBeVisible();
  await grid.identity.start();
  const link = await askForLink(stranger, `${grid.adminUrl}/providers`, FORMER_ADMINISTRATOR);
  expect(grid.mail.mails.slice(before).map((m) => m.to)).toEqual([FORMER_ADMINISTRATOR]);

  await grid.admin.stop();
  await grid.admin.start({ IOGRID_ADMIN_EMAILS: ADMINISTRATOR });
  expect((await stranger.goto(link))?.status()).toBe(403);
  for (const headers of [
    undefined,
    // Makes the middleware of this version of Next.js step aside.
    { "x-middleware-subrequest": Array(5).fill("src/middleware").join(":") },
  ]) {
    const list = await stranger.request.post(`${grid.adminUrl}/api/v1/admin/providers/list`, { headers, data: {} });
    expect(list.status()).toBe(403);
    const rules = await stranger.request.get(`${grid.adminUrl}/api/v1/admin/abuse-queue`, { headers });
    expect(rules.status()).toBe(403);
  }
});

const billingPage = () => `${grid.webUrl}/balance`;
const buyPage = () => `${grid.webUrl}/balance/buy`;
const sendPage = () => `${grid.webUrl}/balance/send`;
/** What came and went, without the head of the list. The newest line, and the first order that is not in it. */
const lines = (page: Page) => page.getByTestId("history").locator("li.led:not(.hd)");
const newest = (page: Page) => lines(page).first();
const newestOrder = (page: Page) => page.getByTestId("top-up").first();
/** What the ledger says that this workspace can use, in GRID. Before its first entry it has no account: 0. */
const credit = (workspace: string) =>
  inside("billing", async (sql) => {
    const [a] = await sql`
      SELECT available / 1e9 AS grid, available = (SELECT sum(available) FROM credit_entry WHERE workspace_id = ${workspace}) AS right
        FROM credit_account WHERE workspace_id = ${workspace}`;
    if (!a) return 0;
    expect(a.right, "the balance is the sum of the entries").toBe(true);
    return Number(a.grid);
  });

/** Orders on the page and returns the payment, on the page of Ping. */
async function order(page: Page, units: number) {
  await page.goto(buyPage());
  await page.getByLabel(/How many GRID/).fill(String(units));
  await page.keyboard.press("Enter");
  await page.waitForURL(`${grid.ping.url}/pay/*`);
  return page.url().split("/").at(-1)!;
}

/** What a buyer does on the page of Ping, without a browser of his own. */
const pays = (payment: string, how = "played") =>
  fetch(`${grid.ping.url}/pay/${payment}`, { method: "POST", body: new URLSearchParams({ how }), redirect: "manual" });
/** What happens to a payment without its buyer. */
const at = (payment: string, what: string) => fetch(`${grid.ping.url}/do/${payment}/${what}`, { method: "POST" });

/** What build-gateway asks billing-svc for. */
async function build(id: string, end: "" | "/close", body: object) {
  const res = await fetch(`${grid.billing.url}/v1/credit/holds/${id}${end}`, {
    method: "POST",
    headers: { Authorization: `Bearer ${grid.token}`, "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  expect(res.status, await res.text()).toBe(200);
}

/** The row that build-gateway has of a build or a phone which has run for this long. */
async function runs(id: string, workspace: string, milliseconds: number) {
  const started = new Date(Date.now() - milliseconds).toISOString();
  const record = { id, workspace_id: workspace, status: "running", submitted_at: started, started_at: started };
  const credit = {
    open: true,
    price_per_minute: "500000000",
    reserved: "30000000000",
    reserved_minutes: 60,
    charged: "0",
    api_key: "the first key",
    asked_at: started,
  };
  await inside("builds", async (sql) => {
    await sql`INSERT INTO build_gateway_builds (id, workspace_id, status, submitted_at, record, job, credit)
      VALUES (${id}, ${workspace}, 'running', ${started}, ${sql.json(record)}, '{}', ${sql.json(credit)})`;
  });
}

/** The mails to somebody with this sentence. */
const mailsThatSay = (what: string, email: string) => notices!.mails.filter((m) => m.to === email && m.text.includes(what));
const arrivals = (email: string) => mailsThatSay("Your GRID are here.", email);
/** Starts billing-svc again: then it tells at once what is new, and else within a minute. */
async function tellsNow() {
  await grid.billing.stop();
  await grid.billing.start();
}

const MONEY = ["[data-testid=balance]", "[data-testid=history]"];
const BUYS = ["[data-testid=buy-tokens]"];

/** On a phone nothing is wider than the page, and the page has the whole screen: the menu stands above it. */
async function fitsAPhone(page: Page) {
  const size = page.viewportSize()!;
  await page.setViewportSize({ width: 390, height: 844 });
  await expect
    .poll(() =>
      page.evaluate(() => {
        const main = document.querySelector("main")!;
        const over = [document.documentElement, main].map((e) => e.scrollWidth - e.clientWidth);
        return { over, width: main.clientWidth };
      }),
    )
    .toEqual({ over: [0, 0], width: 390 });
  await page.setViewportSize(size);
}

/** WCAG 2.2 AA, as tests/a11y asks for it, in each colour scheme that the website has. */
async function accessible(page: Page, include: string[], schemes: ("light" | "dark")[]) {
  for (const colorScheme of schemes) {
    await page.emulateMedia({ colorScheme });
    // The website says it with a class, and admin has only what the browser asks for.
    if (!atAdmin(page)) await expect(page.locator("html.dark")).toHaveCount(colorScheme === "dark" ? 1 : 0);
    // A button fades from one scheme to the other. Halfway its colours are nobody's. It is asked how far each one is:
    // the promise `finished` never comes for what lies in a closed `details`, because the browser draws nothing there.
    const fading = () =>
      document.getAnimations().filter((a) => a instanceof CSSTransition && a.playState === "running").length;
    await expect.poll(() => page.evaluate(fading)).toBe(0);
    const axe = new AxeBuilder({ page });
    for (const part of include) axe.include(part);
    const { violations } = await axe
      .withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa", "best-practice"])
      .analyze();
    expect(violations.map((v) => [v.id, ...v.nodes.map((n) => [n.html, n.failureSummary])]), colorScheme).toEqual([]);
  }
}

/** What somebody sees works on a phone and in both colour schemes. */
async function forCustomers(page: Page, include: string[]) {
  await fitsAPhone(page);
  await accessible(page, include, ["light", "dark"]);
}

test("an owner buys tokens through Ping, and a build uses them", async () => {
  // It waits for a minute of the build to pass, beside all it looks at: 50 to 60 seconds on a machine of the round.
  test.setTimeout(150_000);
  const { page, workspace: ws } = first;
  // From here on people get mails about what happens. The steps before this one count each mail that comes.
  notices = await startNotices(POD);
  const token = path.join(tmp, "token");
  writeFileSync(token, `${POD}\n`);
  await grid.identity.stop();
  await grid.identity.start({
    IOGRID_MAILS: "true",
    IOGRID_SITE_URL: grid.webUrl,
    IOGRID_NOTICE_URL: notices.url,
    IOGRID_NOTICE_TOKEN_PATH: token,
  });
  // A website that has just asked whether there are codes believes the answer for a minute.
  await grid.web.stop();
  await grid.web.start();
  await page.goto(billingPage());
  const balance = page.getByTestId("available");
  const returned = page.getByTestId("returned");
  await expect(balance).toHaveText("12.5");
  await expect(page.getByTestId("balance")).toContainText("Test money: it pays here, and is not real money yet.");
  await forCustomers(page, MONEY);
  await page.getByTestId("balance").getByRole("link", { name: "Buy GRID" }).click();
  const buy = page.getByTestId("buy-tokens");
  // The number that most people take stands there with its price, and four are one press away.
  await expect(page.getByLabel(/How many GRID/)).toHaveValue("100");
  await expect(page.locator("#tokens-sum")).toHaveText("$8.00");
  await expect(buy.locator("[aria-pressed]")).toHaveText(["25", "50", "100", "250"]);
  await expect(buy.locator("[aria-pressed=true]")).toHaveText("100");
  await forCustomers(page, BUYS);
  await buy.getByRole("button", { name: "250 GRID", exact: true }).click();
  await expect(page.locator("#tokens-sum")).toHaveText("$20.00");
  await expect(buy).toContainText("Then you have 262.5 GRID");
  await expect(buy).toContainText("Today it is a test: no real money moves.");
  await forCustomers(page, BUYS);

  // A wrong number has its sentence while he types, and a thousand is one however he writes it.
  const units = page.getByLabel(/How many GRID/);
  for (const wrong of ["0", "abc", "1.5", "99999999"]) {
    await units.fill(wrong);
    await expect(units).toHaveAttribute("aria-invalid", "true");
    await expect(page.locator("#tokens-sum")).toHaveText(/^(Write a number|From 10 GRID on|1,000 GRID at a time)/);
    await expect(buy.getByRole("button", { name: /^Pay/ })).toHaveText("Pay");
  }
  await forCustomers(page, BUYS);
  for (const thousand of ["1,000", "1 000", "1000"]) {
    await units.fill(thousand);
    await expect(page.getByRole("button", { name: "Pay $80.00" })).toBeEnabled();
    await expect(units).not.toHaveAttribute("aria-invalid", "true");
  }
  await units.fill("200");

  // The page of Ping names the balance as it stands here, so he sees that he pays for his own.
  const sign = `ioGrid balance ${`${ws.slice(0, 4)}-${ws.slice(4, 8)}`.toUpperCase()}`;
  await expect(buy).toContainText(`Its page says: ${sign}.`);
  await page.getByRole("button", { name: "Pay $16.00" }).click();
  await page.waitForURL(`${grid.ping.url}/pay/*`);
  await expect(page.getByText(`from ${sign}`)).toBeVisible();

  // It does not work the first time. The payment stays open, and nothing says that it is over.
  await page.getByRole("button", { name: "Pay, but it fails" }).click();
  await page.waitForURL(`${grid.ping.url}/pay/*failed`);
  await page.getByRole("link", { name: "Back without paying" }).click();
  await expect(returned.getByRole("heading", { name: "Not paid yet" })).toBeVisible();
  await expect(returned).toHaveAttribute("data-state", "waiting");
  await expect(returned).not.toContainText("being confirmed");
  await expect(returned.getByRole("progressbar", { name: "Time left to pay" })).toBeVisible();
  await expect(balance).toHaveText("12.5");
  expect(await credit(ws)).toBe(12.5);
  await forCustomers(page, ["[data-testid=returned]"]);

  // He pays the same one after all: one purchase, and its tokens once.
  await returned.getByRole("link", { name: "Continue to the payment" }).click();
  await page.getByRole("button", { name: "Pay", exact: true }).click();
  await expect(returned.getByRole("heading", { name: "200 GRID are here." })).toBeVisible();
  await expect(returned).toContainText("You have 212.5 GRID.");
  const back = new URL(page.url());
  expect([...back.searchParams.keys()].sort()).toEqual(["payment", "topup", "workspace"]);
  await expect(balance).toHaveText("212.5");
  await expect(returned).toContainText("It was a test payment: nobody was charged.");
  await expect(returned.getByRole("link", { name: "Open a phone" })).toHaveAttribute("href", `/phones?workspace=${ws}`);
  await expect(page.getByTestId("top-up")).toHaveCount(0);
  await expect(lines(page).filter({ hasText: "Bought" })).toHaveCount(1);
  await expect(newest(page)).toContainText("16.00 dollars, paid with Ping.");
  await expect(newest(page)).toContainText("+200");
  expect(await credit(ws)).toBe(212.5);
  await forCustomers(page, ["[data-testid=returned]", ...MONEY]);

  // A build for at most an hour holds what an hour costs. While it runs the balance goes down with
  // each minute that begins, and nobody loads the page again for it: here from the fifth to the sixth.
  const id = crypto.randomUUID().replaceAll("-", "");
  await build(id, "", { workspace_id: ws, api_key: "the first key", timeout_secs: 3600, platform: "ios" });
  await page.goto(billingPage());
  await expect(balance).toHaveText("212.5");
  await expect(page.getByTestId("held")).toContainText("30 GRID");
  await runs(id, ws, 5 * 60_000 - 15_000);
  await page.reload();
  await expect(balance).toHaveText("210");
  await expect(page.getByTestId("held")).toContainText("27.5 GRID");
  await expect(balance).toHaveText("209.5", { timeout: 60_000 });
  await expect(page.getByTestId("held")).toContainText("27 GRID");
  await expect(newest(page)).toContainText("An app");
  await expect(newest(page)).toContainText("Being built for 6 minutes so far.");
  await expect(newest(page)).toContainText("−3");
  await forCustomers(page, MONEY);

  // Without the service that knows what runs, the page says that these minutes are missing.
  await grid.builds.stop();
  await page.reload();
  await expect(balance).toHaveText("212.5");
  await expect(page.getByTestId("held")).toContainText("Its minutes are not taken off yet");
  await grid.builds.start();

  // It pays for the minutes it took.
  const end = Date.now();
  await build(id, "/close", {
    workspace_id: ws,
    started_at: new Date(end - 600_000).toISOString(),
    finished_at: new Date(end).toISOString(),
    provider_id: crypto.randomUUID(),
  });
  await inside("builds", (sql) => sql`DELETE FROM build_gateway_builds WHERE id = ${id}`);
  await page.reload();
  await expect(balance).toHaveText("207.5");
  await expect(page.getByTestId("held")).toHaveCount(0);
  await expect(newest(page)).toContainText("Built for 10 minutes.");
  await expect(newest(page)).toContainText("−5");
  await forCustomers(page, MONEY);

  // What he has bought has a receipt, and it says what he has paid.
  await lines(page).filter({ hasText: "Bought" }).getByRole("link", { name: "receipt" }).click();
  await expect(page.getByTestId("receipt")).toContainText("200 GRID");
  await expect(page.getByTestId("receipt")).toContainText("16.00 dollars");
  await expect(page.getByTestId("receipt")).toContainText(sign);
  await expect(page.getByTestId("receipt")).toContainText("Test payment, nobody was charged");
  await expect(page.getByTestId("receipt")).toContainText("This is a receipt, not a tax invoice.");
  await forCustomers(page, ["[data-testid=receipt]"]);

  // One mail told him, without the amount: it lies open on its way. Its button opens the balance.
  await tellsNow();
  await expect.poll(() => arrivals(FIRST).length, { timeout: 30_000 }).toBe(1);
  const { text } = arrivals(FIRST)[0]!;
  expect(text).toContain("It was a test payment: nobody was charged.");
  expect(text).toContain("They are in your own balance, and so is the receipt.");
  expect(text).toContain(`${grid.webUrl}/balance?workspace=${first.workspace}\n`);
  expect(text).not.toMatch(/\b200\b|16\.00/);
});

test("each end of a payment has its sentence, and is counted once", async () => {
  const { page, workspace: ws } = first;
  const returned = page.getByTestId("returned");

  // The payer is checked first. The page shows the end of it without being loaded again.
  let payment = await order(page, 10);
  await page.getByRole("button", { name: "Pay, and be checked for longer" }).click();
  await expect(returned).toHaveAttribute("data-state", "checking");
  expect(await credit(ws)).toBe(207.5);
  await at(payment, "clear");
  await expect(returned).toContainText("10 GRID are here.", { timeout: 20_000 });
  expect(await credit(ws)).toBe(217.5);

  // He pays and closes the page.
  payment = await order(page, 10);
  await page.goto("about:blank");
  await grid.gateway.stop(); // Ping has to send its message again
  await pays(payment);
  await grid.gateway.start();
  await expect.poll(() => credit(ws), { timeout: 20_000 }).toBe(227.5);

  // Ping gives that one back to him, and the tokens go with it.
  await at(payment, "back");
  expect(await credit(ws)).toBe(217.5);
  await page.goto(billingPage());
  await expect(newest(page)).toContainText("Money back");
  await expect(newest(page)).toContainText("−10");
  await expect(page.getByTestId("top-up")).toHaveCount(0);

  // He comes back without paying, and later his time is over.
  payment = await order(page, 10);
  await page.getByRole("link", { name: "Back without paying" }).click();
  await expect(returned).toContainText("Not paid yet");
  await expect(returned.getByRole("link", { name: "Continue to the payment" })).toHaveAttribute("href", new RegExp(payment));
  await at(payment, "expire");
  await expect(returned).toContainText("Time is over for this order.", { timeout: 20_000 });
  expect(await credit(ws)).toBe(217.5);
  // His money arrives after that, and then a second time.
  await pays(payment);
  await page.reload();
  await expect(returned).toContainText("Your payment came after its time, and it counts all the same.");
  expect(await credit(ws)).toBe(227.5);
  await pays(payment);
  await expect.poll(() => credit(ws)).toBe(237.5);
  await page.reload();
  await expect(returned).toContainText("You have paid more than once, so you have got the GRID of each payment.");

  // The payment is given up on the page of Ping.
  payment = await order(page, 10);
  await at(payment, "cancel");
  await page.goto(billingPage());
  await expect(newest(page)).toContainText("Bought"); // the list is there
  await expect(returned).toHaveCount(0);
  await expect(page.getByTestId("top-up")).toHaveCount(0);

  // Another amount than the price arrives: a person looks at it, and nothing is added by itself.
  payment = await order(page, 10);
  await page.getByRole("button", { name: "Pay a wrong amount" }).click();
  await expect(returned).toContainText("We look at it");
  await expect(returned).toContainText("Another amount than the price has arrived.");
  expect(await credit(ws)).toBe(237.5);
  await forCustomers(page, ["[data-testid=returned]", ...MONEY]);
});

test("a buyer cancels an order, and money that comes after all is still his", async () => {
  const { page, workspace: ws } = first;
  const returned = page.getByTestId("returned");
  const payment = await order(page, 10);
  await page.getByRole("link", { name: "Back without paying" }).click();
  await expect(returned).toContainText("Not paid yet");
  const way = page.url();

  // He opens the page without the order in the address: it stands there all the same.
  await page.goto(billingPage());
  await expect(returned).toContainText("Not paid yet");

  // While the services do not answer nothing changes, and the page says so.
  await page.goto(way);
  // The page has its order before the service goes away under it.
  await expect(returned.getByRole("button", { name: "Cancel this order" })).toBeVisible();
  await grid.gateway.stop();
  await returned.getByRole("button", { name: "Cancel this order" }).click();
  await expect(returned.getByRole("alert")).toContainText("nothing has changed");
  await grid.gateway.start();
  await returned.getByRole("button", { name: "Cancel this order" }).click();
  await expect(page.getByRole("status").filter({ hasText: "The order is cancelled. Nothing was charged. If the payment tab is still open, close it." })).toBeVisible();
  await expect(returned).toHaveCount(0);
  await expect(page.getByTestId("top-up").filter({ hasText: "Not paid yet" })).toHaveCount(0);
  await forCustomers(page, MONEY);
  expect(await credit(ws)).toBe(237.5);
  await page.goto(billingPage());
  await expect(page.getByTestId("history")).toBeVisible();
  await expect(page.getByTestId("top-up").filter({ hasText: "Not paid yet" })).toHaveCount(0);

  await pays(payment);
  await expect.poll(() => credit(ws)).toBe(247.5);
  await page.goto(way);
  await expect(returned).toContainText("10 GRID are here.");
  await expect(returned).toContainText("You have 247.5 GRID.");
  await expect(returned).toContainText("Your payment came after its time, and it counts all the same.");
});

test("back on a device without a session, the page says what became of the payment, and nothing else", async () => {
  const context = await newContext();
  const page = await context.newPage();
  const [some] = await inside(
    "billing",
    (sql) => sql`SELECT id FROM topup WHERE workspace_id = ${first.workspace} ORDER BY created_at DESC LIMIT 1`,
  );
  for (const [topup, says] of [
    [some!.id, "10 GRID are in your balance."],
    [crypto.randomUUID(), "If you have paid, your payment is with Ping."],
  ]) {
    const way = `/balance?workspace=${first.workspace}&topup=${topup}&payment=made-up`;
    await page.goto(`${grid.webUrl}${way}`);
    await expect(page).toHaveURL((url) => url.pathname === "/payment" && url.searchParams.get("callbackUrl") === way);
    await expect(page.getByRole("heading", { level: 1, name: says })).toBeVisible();
    const main = page.locator("main");
    await expect(main.getByRole("link", { name: "Sign in" })).toHaveAttribute("href", `/in?${new URLSearchParams({ to: way })}`);
    await expect(main.getByRole("status")).toContainText(says);
    await expect(main).not.toContainText(/private beta|247|\$/);
    await forCustomers(page, ["main"]);
  }
  await context.close();
});

test("a second person buys for himself, and sees nothing of the first one's purchases", async () => {
  // Nobody has given this workspace anything.
  const { page, workspace: ws } = second;
  await page.goto(billingPage());
  await expect(page.getByTestId("history")).toContainText("Nothing yet.");
  const [theirs] = await inside("billing", (sql) => sql`SELECT id FROM topup WHERE workspace_id = ${first.workspace} LIMIT 1`);
  await page.goto(`${billingPage()}?workspace=${ws}&topup=${theirs!.id}&payment=made-up`);
  await expect(page.getByTestId("available")).toHaveText("0");
  await expect(page.getByTestId("returned")).toHaveCount(0);
  await expect(page.getByTestId("top-up")).toHaveCount(0);

  await order(page, 10);
  await page.getByRole("button", { name: "Pay", exact: true }).click();
  await expect(page.getByTestId("returned")).toContainText("10 GRID are here.");
  await expect(page.getByTestId("returned")).toContainText("You have 10 GRID.");
  await expect(page.getByTestId("top-up")).toHaveCount(0);
  await expect(lines(page)).toHaveCount(1);
  expect(await credit(ws)).toBe(10);
  expect(await credit(first.workspace)).toBe(247.5);

  // The receipt of the first one is not there for him.
  await page.goto(`${billingPage()}/receipt/${theirs!.id}?workspace=${ws}`);
  await expect(page.getByTestId("no-receipt")).toBeVisible();
  await expect(page.getByTestId("receipt")).toHaveCount(0);

  // Each payment that is credit is one mail to the person who made it. billing-svc starts again here and tells all
  // the older ones once more before this one, so when his mail is there, a second one to the first person would be too.
  await tellsNow();
  await expect.poll(() => arrivals(SECOND).length, { timeout: 30_000 }).toBe(1);
  const [paid] = await inside(
    "billing",
    (sql) => sql`SELECT count(*)::int AS all, count(*) FILTER (WHERE taken_back = 0)::int AS kept
                   FROM ping_money WHERE workspace_id = ${first.workspace} AND state = 'booked'`,
  );
  const his = arrivals(FIRST);
  // Where the money went back to him, the mail may have left before that.
  expect(his.length).toBeGreaterThanOrEqual(paid!.kept);
  expect(his.length).toBeLessThanOrEqual(paid!.all);
  expect(his.some((m) => m.text.includes("Your payment came after its time, and it counts all the same."))).toBe(true);
});

/** A wallet at Ping: it signs what a link asks for and brings the proof to the API. */
function pingWallet() {
  const { publicKey, privateKey } = generateKeyPairSync("ed25519");
  const address = base58(publicKey.export({ format: "der", type: "spki" }).subarray(-32));
  const site = new URL(grid.webUrl).host;
  return {
    address,
    last: address.slice(-4),
    async answers(link: string) {
      expect(link).toMatch(/^cash:\/\/connect\?to=iogrid&ask=[A-Za-z0-9]{32}$/);
      const ask = link.slice(-32);
      const now = Date.now();
      const message = [
        `${site} wants you to sign in with your Solana account:`,
        address,
        "",
        "Connect this Ping wallet to ioGrid. This moves no money and gives no right to spend.",
        "",
        `URI: https://${site}`,
        "Version: 1",
        "Chain ID: devnet",
        `Nonce: ${ask}`,
        `Issued At: ${new Date(now).toISOString()}`,
        `Expiration Time: ${new Date(now + 600_000).toISOString()}`,
      ].join("\n");
      const res = await fetch(`${grid.gateway.url}/api/v1/wallet-proofs`, {
        method: "POST",
        headers: { "content-type": "application/json" },
        body: JSON.stringify({ ask, network: "devnet", address, message, signature: base58(sign(null, Buffer.from(message), privateKey)) }),
      });
      return res.status;
    },
  };
}

test("a customer connects his Ping wallet with a code, and only his own yes counts", async () => {
  const context = await newContext();
  const page = await signIn(context, WITH_PING);
  const id = await userId(page);
  await page.goto(sendPage());
  const card = page.getByTestId("wallet");
  const wallets = () => inside("billing", (sql) => sql`SELECT wallet FROM payout_wallet WHERE owner_user_id = ${id}`);
  const code = async () => {
    await card.getByRole("button", { name: "Connect my Ping wallet" }).click();
    return (await card.getByRole("link", { name: "Ping is on this device" }).getAttribute("href"))!;
  };
  await forCustomers(page, ["[data-testid=wallet]"]);

  // Somebody else has seen the code and was faster. The page shows whose wallet it is, and he says no.
  const [stranger, his] = [pingWallet(), pingWallet()];
  let link = await code();
  await expect(card.getByRole("img", { name: "QR code that opens Ping" })).toBeVisible();
  await forCustomers(page, ["[data-testid=wallet]"]);
  expect(await stranger.answers(link)).toBe(200);
  await expect(card.getByRole("heading", { name: `Connect the wallet that starts with ${stranger.address.slice(0, 4)} and ends in ${stranger.last}?` })).toBeVisible();
  expect(await his.answers(link)).toBe(409);
  await card.getByRole("button", { name: "No, this is not my wallet" }).click();
  await expect(card).toContainText("Nothing was connected.");
  await expect.poll(() => stranger.answers(link)).toBe(404);

  // His own. He loads the page again before he says yes.
  link = await code();
  expect(await his.answers(link)).toBe(200);
  expect(await his.answers(link)).toBe(200);
  const question = card.getByRole("heading", { name: `Connect the wallet that starts with ${his.address.slice(0, 4)} and ends in ${his.last}?` });
  await expect(question).toBeVisible();
  await page.reload();
  await expect(question).toBeVisible();
  await forCustomers(page, ["[data-testid=wallet]"]);
  expect(await wallets()).toHaveLength(0);

  await card.getByRole("button", { name: "Yes" }).click();
  await expect(card).toContainText(`Your wallet that ends in ${his.last} is connected.`);
  expect((await wallets()).map((w) => w.wallet)).toEqual([his.address]);
  // A mail tells him, in case that it was somebody else. It does not say which wallet: it lies open on its way.
  await tellsNow();
  const connected = () => mailsThatSay("A wallet was connected to your account.", WITH_PING);
  await expect.poll(() => connected().length, { timeout: 30_000 }).toBe(1);
  expect(connected()[0]!.text).not.toContain(his.last);
  await forCustomers(page, ["[data-testid=wallet]"]);

  await card.getByRole("button", { name: /^Disconnect/ }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Disconnect" }).click();
  await expect(card).toContainText("Your wallet is disconnected.");
  await expect(card.getByRole("button", { name: "Connect my Ping wallet" })).toBeVisible();

  for (const service of [grid.gateway, grid.billing, grid.web]) {
    expect(service.log(100_000), service.name).not.toContain(link.slice(-32));
  }
  await context.close();
});

test("a customer sends GRID from his balance to his wallet, and the balance is right at each step", async () => {
  const context = await newContext();
  const page = await signIn(context, SENDS);
  const ws = await workspace(page);
  const granted = await fetch(`${grid.billing.url}/v1/credit/grants`, {
    method: "POST",
    headers: { Authorization: `Bearer ${grid.token}`, "Content-Type": "application/json" },
    body: JSON.stringify({ id: crypto.randomUUID(), workspace_id: ws, amount: "100000000000", by: "a test", reason: "to send" }),
  });
  expect(granted.status, await granted.text()).toBe(200);

  // Without a wallet there is nothing to send to.
  await page.goto(billingPage());
  await expect(page.getByTestId("available")).toHaveText("100");
  await page.getByTestId("balance").getByRole("link", { name: "Send", exact: true }).click();
  const card = page.getByTestId("wallet");
  await expect(page.getByRole("heading", { name: "First you need a wallet.", level: 1 })).toBeVisible();
  await expect(card.getByLabel(/How many GRID/)).toHaveCount(0);
  await card.getByRole("button", { name: "Connect my Ping wallet" }).click();
  const his = pingWallet();
  expect(await his.answers((await card.getByRole("link", { name: "Ping is on this device" }).getAttribute("href"))!)).toBe(200);
  await card.getByRole("button", { name: "Yes" }).click();
  await expect(card).toContainText(`Your wallet that ends in ${his.last} is connected.`);
  await page.waitForTimeout(1_100); // a new wallet waits
  await page.reload();

  // How many, is this right, sent. Nothing leaves before the second step, and beside it stands what stays.
  const step = (name: string) => page.getByRole("heading", { name, level: 1 });
  const stays = page.getByTestId("stays");
  const amount = card.getByLabel(/How many GRID/);
  await expect(stays).toHaveText("100");
  await amount.fill("100.5");
  await expect(card.getByRole("alert").filter({ hasText: "The most is 100 GRID right now." })).toBeVisible();
  await forCustomers(page, ["[data-testid=wallet]"]);
  await amount.fill("25");
  await expect(stays).toHaveText("75");
  await card.getByRole("button", { name: "Look at it once more" }).click();
  await expect(step("Is this right?")).toBeVisible();
  await expect(card).toContainText(his.last);
  await forCustomers(page, ["[data-testid=wallet]"]);
  expect(await credit(ws)).toBe(100);
  await card.getByRole("button", { name: "Send 25 GRID" }).click();
  await expect(step("Sent.")).toBeVisible();
  await expect(card).toContainText(`25 GRID are on their way to My Ping wallet, which ends in ${his.last}.`);
  await expect(stays).toHaveText("75");
  await expect(amount).toHaveCount(0);
  await forCustomers(page, ["[data-testid=wallet]"]);
  expect(await credit(ws)).toBe(75);
  await card.getByRole("link", { name: "Good" }).click();
  await expect(page.getByTestId("available")).toHaveText("75");
  await expect(newest(page)).toContainText("On its way");
  await expect(newest(page)).toContainText("−25");
  await forCustomers(page, MONEY);
  await page.goto(sendPage());
  await expect(step("Sent.")).toBeVisible();

  // Whoever sends from another tab meanwhile, or names another wallet, sends nothing.
  const id = await userId(page);
  const [wallet] = await inside("billing", (sql) => sql`SELECT id FROM payout_wallet WHERE owner_user_id = ${id}`);
  const again = (more: object) =>
    ask(page, "POST", "/api/v1/customer/billing/sends", {
      id: crypto.randomUUID(), workspace_id: ws, amount: "1000000000", wallet: Number(wallet!.id), ...more,
    });
  hasStatus(409, await again({}));
  hasStatus(400, await again({ address: pingWallet().address }));
  hasStatus(403, await again({ workspace_id: first.workspace }));
  expect(await credit(ws)).toBe(75);

  // The chain did not take it. No payout-svc runs here, so this is what it would write.
  const underway = () =>
    inside("billing", async (sql) => {
      const all = await sql`SELECT id, wallet, amount FROM owner_payout WHERE owner_user_id = ${id} AND paid_at IS NULL AND returned_at IS NULL`;
      expect(all).toHaveLength(1);
      expect(all[0]!.wallet).toBe(his.address);
      return all[0]!;
    });
  const failed = await underway();
  await inside("billing", (sql) => sql`SELECT payout_return(${failed.id}, 'your wallet cannot take the token')`);
  await expect(card).toContainText("25 GRID did not arrive and went back to your balance: your wallet cannot take the token.", { timeout: 40_000 });
  await expect(step("It came back.")).toBeVisible();
  await expect(stays).toHaveText("100");
  await page.goto(billingPage());
  await expect(page.getByTestId("available")).toHaveText("100");
  await expect(newest(page)).toContainText("Your wallet cannot take the token");
  await page.goto(sendPage());

  // All of it. The answer gets lost on its way back, and the page finds out by itself. It arrives.
  await page.route("**/api/v1/customer/billing/sends", async (route) => {
    await route.fetch();
    await route.abort();
  }, { times: 1 });
  await card.getByRole("button", { name: "All 100 GRID" }).click();
  await card.getByRole("button", { name: "Look at it once more" }).click();
  await card.getByRole("button", { name: "Send 100 GRID" }).click();
  await expect(card).toContainText(`100 GRID are on their way to My Ping wallet, which ends in ${his.last}.`);
  await expect(card.getByRole("textbox")).toHaveCount(0);
  await expect(stays).toHaveText("0");
  const sent = await underway();
  expect(String(sent.amount)).toBe("100000000000");
  const transfer = base58(new Uint8Array(64).fill(7));
  await inside("billing", (sql) => sql`SELECT payout_seen(${transfer}, ${sent.id}, 'a test')`);
  await expect(card).toContainText(`100 GRID arrived in your wallet that ends in ${his.last}.`, { timeout: 40_000 });
  await expect(step("It has arrived.")).toBeVisible();
  const transferred = (where: Locator) => expect(where.getByRole("link", { name: /^see the transfer/i })).toHaveAttribute("href", new RegExp(transfer));
  await transferred(card);
  await forCustomers(page, ["[data-testid=wallet]"]);
  await card.getByRole("link", { name: "Good" }).click();
  await expect(page.getByTestId("available")).toHaveText("0");
  await transferred(newest(page));
  await forCustomers(page, MONEY);
  expect(await credit(ws)).toBe(0);
  await context.close();
});

/** An administrator has checked this Mac: customers may build on it. */
async function check(mac: string) {
  const marked = await fetch(`${grid.providers.url}/internal/v1/providers/${mac}/build-trust`, {
    method: "PUT",
    headers: { Authorization: `Bearer ${grid.token}`, "Content-Type": "application/json" },
    body: JSON.stringify({ trusted: true, by: crypto.randomUUID(), reason: "a test" }),
  });
  expect(marked.status, await marked.text()).toBe(200);
}

/** A Mac of this person that nobody has checked yet. */
async function newMac(owner: string) {
  const mac = crypto.randomUUID();
  await inside("providers", (sql) => sql`INSERT INTO providers (id, owner_user_id, display_name, public_key)
    VALUES (${mac}, ${owner}, ${`Mac ${mac}`}, ${Buffer.from(mac.replaceAll("-", ""))})`);
  return mac;
}

test("whoever earns with his Mac and buys tokens too has one wallet, the same on every page", async () => {
  test.setTimeout(300_000); // the ledger looks once a minute
  // His page counts since the first of the month, by his clock. Where he is it is noon: all of his work today is in this month.
  const behind = new Date().getUTCHours() - 12;
  const context = await newContext({ timezoneId: `Etc/GMT${behind < 0 ? behind : `+${behind}`}` });
  const page = await signIn(context, HAS_A_MAC);
  const [id, ws] = [await userId(page), await workspace(page)];
  const bar = page.getByTestId("bar-balance");
  await expect(page.getByTestId("balance")).toHaveText("0");

  // Somebody else has a build of 40 minutes on his Mac: he earns 85 % of 20 GRID.
  const mac = await newMac(id);
  await check(mac);
  const theirs = crypto.randomUUID();
  const granted = await fetch(`${grid.billing.url}/v1/credit/grants`, {
    method: "POST",
    headers: { Authorization: `Bearer ${grid.token}`, "Content-Type": "application/json" },
    body: JSON.stringify({ id: crypto.randomUUID(), workspace_id: theirs, amount: "100000000000", by: "a test", reason: "to build" }),
  });
  expect(granted.status, await granted.text()).toBe(200);
  const its = crypto.randomUUID().replaceAll("-", "");
  await build(its, "", { workspace_id: theirs, api_key: "their key", timeout_secs: 3600, platform: "ios" });
  const end = Date.now();
  await build(its, "/close", {
    workspace_id: theirs,
    started_at: new Date(end - 2_400_000).toISOString(),
    finished_at: new Date(end).toISOString(),
    provider_id: mac,
    owner_user_id: id,
    ordered_by: first.id,
  });
  await expect.poll(() => credit(ws), { timeout: 100_000 }).toBe(17);

  // It stands in the bar of the page with his Macs, and leads to the balance. Nothing is bought yet.
  await page.goto(`${grid.webUrl}/macs`);
  await expect(bar).toHaveText("17");
  await expect(page.getByTestId("earned")).toContainText("17 GRID");
  await expect(page.getByRole("list", { name: "What ran on it" }).getByRole("listitem")).toHaveText([/An app was built.*, 40 minutes\+17$/]);
  await bar.click();
  await expect(page).toHaveURL(billingPage());
  await expect(page.getByRole("heading", { name: "Balance", level: 1 })).toBeVisible();
  const sum = page.getByTestId("balance");
  await expect(page.getByTestId("available")).toHaveText("17");
  await expect(sum).toContainText("GRID, yours to use");
  await expect(sum).not.toContainText("bought, still here"); // there is no sum to show yet

  // He buys. The page and its bar say the new sum, and all of it pays for phones.
  await order(page, 100);
  await page.getByRole("button", { name: "Pay", exact: true }).click();
  await expect(page.getByTestId("returned")).toContainText("100 GRID are here.");
  await expect(page.getByTestId("returned")).toContainText("You have 117 GRID.");
  await expect(bar).toHaveText("117");
  await expect(page.getByTestId("available")).toHaveText("117");
  await expect(sum).toContainText(/100\s*bought, still here/);
  await expect(sum).toContainText(`17earned by Mac ${mac}, still here`);
  await expect(lines(page)).toHaveCount(2);
  await expect(newest(page)).toContainText("Bought");
  await expect(lines(page).last()).toContainText(`Mac ${mac}`);
  await expect(lines(page).last()).toContainText("Worked for one app.");
  await expect(lines(page).last()).toContainText("+17");
  await forCustomers(page, ["header", ...MONEY]);
  expect(await credit(ws)).toBe(117);

  for (const path of ["/home", "/phones", "/balance/earned", "/you"]) {
    await page.goto(`${grid.webUrl}${path}`);
    await expect(path === "/home" ? page.getByTestId("balance") : bar, path).toHaveText("117");
    await fitsAPhone(page);
  }
  // The public page is for strangers: it leads him inside, to the same number.
  await page.goto(grid.webUrl);
  await expect(page).toHaveURL(`${grid.webUrl}/home`);
  await expect(page.getByTestId("balance")).toHaveText("117");
  // From there one press leads to the page where he buys, and the button that pays stands on its first screen.
  await page.getByRole("link", { name: "Buy", exact: true }).first().click();
  await expect(page).toHaveURL(buyPage());
  await expect(page.getByTestId("buy-tokens")).toContainText("Then you have 217 GRID");
  const size = page.viewportSize()!;
  await page.setViewportSize({ width: 390, height: 664 });
  await expect(page.getByRole("button", { name: "Pay $8.00" })).toBeInViewport({ ratio: 1 });
  await page.setViewportSize(size);

  // In the workspace of somebody else there is what that has, and no word of what he earned but where it is.
  await inside("identity", (sql) => sql`INSERT INTO workspace_members (workspace_id, user_id, role) VALUES (${first.workspace}, ${id}, 'MEMBER')`);
  await page.goto(`${billingPage()}?workspace=${first.workspace}`);
  await expect(page.getByTestId("available")).toHaveText(`${await credit(first.workspace)}`);
  await expect(sum).toContainText("GRID, for all of");
  await expect(sum).not.toContainText("earned by");
  await expect(newest(page)).toBeVisible();
  await expect(lines(page).filter({ hasText: "Worked for" })).toHaveCount(0);
  await page.getByRole("link", { name: "See your own balance" }).click();
  await expect(page.getByTestId("available")).toHaveText("117");
  await context.close();
});

test("what a Mac earns is in the balance of its owner by itself", async () => {
  test.setTimeout(300_000); // the ledger looks once a minute
  const context = await newContext();
  const page = await signIn(context, HAS_TWO_MACS);
  const ws = await workspace(page);
  const id = await userId(page);
  const customer = crypto.randomUUID();
  for (const each of [ws, customer]) {
    const granted = await fetch(`${grid.billing.url}/v1/credit/grants`, {
      method: "POST",
      headers: { Authorization: `Bearer ${grid.token}`, "Content-Type": "application/json" },
      body: JSON.stringify({ id: crypto.randomUUID(), workspace_id: each, amount: "100000000000", by: "a test", reason: "to build" }),
    });
    expect(granted.status, await granted.text()).toBe(200);
  }

  // Two Macs of one owner. An administrator has checked the first one.
  const [checked, unchecked] = [await newMac(id), await newMac(id)];
  await check(checked);

  // Somebody else builds ten minutes on each of them.
  const end = Date.now() - 5_000;
  for (const mac of [checked, unchecked]) {
    const of = crypto.randomUUID().replaceAll("-", "");
    await build(of, "", { workspace_id: customer, api_key: "his key", timeout_secs: 3600, platform: "ios" });
    await build(of, "/close", {
      workspace_id: customer,
      started_at: new Date(end - 600_000).toISOString(),
      finished_at: new Date(end).toISOString(),
      provider_id: mac,
      owner_user_id: id,
      ordered_by: crypto.randomUUID(),
    });
  }
  expect(await credit(customer)).toBe(90);

  await expect.poll(() => credit(ws), { timeout: 100_000 }).toBe(104.25);
  const earnings = async () => (await ask(page, "GET", "/api/v1/provide/earnings")).body;
  expect(await earnings()).toMatchObject({ in_balance: "4250000000", payable: { amount: "4250000000" } });
  await page.goto(billingPage());
  await expect(page.getByTestId("available")).toHaveText("104.25");
  await expect(page.getByTestId("late")).toContainText("+4.25 not in your balance yet."); // they wait for the other Mac
  await expect(page.getByTestId("bar-balance")).toHaveText("104.25");
  await expect(lines(page).filter({ hasText: "Worked for" })).toHaveCount(1);

  // The other Mac is checked too: what it has earned was not lost, and nothing goes in twice.
  await check(unchecked);
  await expect.poll(() => credit(ws), { timeout: 100_000 }).toBe(108.5);
  expect(await earnings()).toMatchObject({ in_balance: "8500000000", payable: { amount: "0" } });

  // What he has earned pays for a build of his own like any other balance.
  const own = crypto.randomUUID().replaceAll("-", "");
  await build(own, "", { workspace_id: ws, api_key: "a key", timeout_secs: 3600, platform: "ios" });
  await build(own, "/close", {
    workspace_id: ws,
    started_at: new Date(end - 600_000).toISOString(),
    finished_at: new Date(end).toISOString(),
    provider_id: crypto.randomUUID(),
  });
  expect(await credit(ws)).toBe(103.5);
  await context.close();
});

test("without Ping nothing is sold, and the page says so", async () => {
  const { page } = first;
  await grid.ping.stop();
  await page.goto(buyPage());
  await page.getByRole("button", { name: "50 GRID", exact: true }).click();
  await page.getByRole("button", { name: "Pay $4.00" }).click();
  await expect(page.getByText("There is no answer right now. Nothing was charged.")).toBeVisible();

  // The old secret is not needed any more: Ping has told us the keys that it signs with.
  writeFileSync(path.join(grid.pingFiles, "events"), "nonsense");
  await page.goto(buyPage());
  await expect(page.getByRole("button", { name: /^Pay/ })).toBeVisible();

  // Somebody writes something else into the file with our own key: nothing is sold until it is right.
  writeFileSync(path.join(grid.pingFiles, "token"), "nonsense");
  await page.goto(buyPage());
  await expect(page.getByTestId("buy-tokens")).toContainText("GRID cannot be bought right now");
  await expect(page.getByRole("button", { name: /^Pay/ })).toHaveCount(0);
  await forCustomers(page, ["[data-testid=buy-tokens]"]);
});

test("an operator settles what is no credit by itself", async () => {
  const { page, workspace: ws } = first;
  await grid.ping.start(); // a new one, that remembers nothing, with new files
  const payment = await order(page, 30);
  await inside("billing", (sql) => sql`DELETE FROM topup WHERE payment_id = ${payment}`); // lost in a restore
  await page.getByRole("button", { name: "Pay", exact: true }).click();

  const admin = await (await newContext()).newPage();
  await comeWithCode(admin, grid.adminUrl, ADMINISTRATOR);
  const waiting = admin.getByTestId("receipt").filter({ hasText: payment });
  await expect(async () => {
    await admin.reload();
    await expect(waiting).toContainText("2.4 USD", { timeout: 1_000 });
  }).toPass();
  await expect(waiting).toContainText("We know no top-up for it.");
  await expect(waiting).toContainText("It is a test payment: nobody was charged.");
  await expect(admin.locator(".still[aria-disabled]")).toHaveCount(0); // what has just come takes no press for a moment
  await waiting.getByText("Put 30 GRID into a balance").click();
  await forCustomers(admin, ["[data-testid=receipt]"]);

  const book = waiting.getByRole("form", { name: /^Put 30 GRID into a balance, for/ });
  await expect(book.getByLabel("The number of the balance")).toHaveValue(ws);
  await book.getByLabel("Why, for our record").fill("the top-up was lost");
  await book.getByRole("button").click();
  await expect(waiting).toHaveCount(0);
  expect(await credit(ws)).toBe(277.5);

  await admin.goto(grid.adminUrl);
  const alarms = admin.getByRole("region", { name: "Before people notice" });
  await expect(alarms).toContainText("2.40 USD arrived through Ping and is no credit");
});
