/**
 * The way of a new customer and of an administrator, on empty databases, with
 * the real services and a real browser. The steps build on each other.
 */
import { execFileSync } from "node:child_process";
import path from "node:path";

import {
  type Browser,
  type BrowserContext,
  expect,
  type Page,
  test,
} from "@playwright/test";
import postgres from "postgres";

import { type Installation, LINKS_AN_HOUR, openLink, startInstallation } from "./services";

test.describe.configure({ mode: "serial" });

// Valkey still has the counts of a run before this one, so everybody is new.
const run = Date.now().toString(36);
const FIRST = `first.customer.${run}@example.org`;
const SECOND = `second.${run}@example.org`;
const AT_THE_API = `from.the.api.${run}@example.org`;
const OTHER_ADDRESS = `first.elsewhere.${run}@example.org`;
const ADMINISTRATOR = `administrator.${run}@example.org`;
const FORMER_ADMINISTRATOR = `former.administrator.${run}@example.org`;

const WEB_LINK = /http:\/\/localhost:\d+\/api\/auth\/callback\/nodemailer\?[^\s"<>]+/;

let grid: Installation;
let browser: Browser;
let first: Person;
let second: Person;

type Person = { page: Page; id: string; workspace: string; key: string };

test.beforeAll(async ({ browser: b }) => {
  test.setTimeout(300_000);
  browser = b;
  grid = await startInstallation([ADMINISTRATOR, FORMER_ADMINISTRATOR]);
});
test.afterEach(async ({}, info) => {
  if (info.status !== info.expectedStatus) console.log(grid?.log());
});
test.afterAll(() => grid?.stop());

async function fillIn(page: Page, email: string) {
  await page.getByLabel("Email").fill(email);
  await page.getByRole("button", { name: "Send magic link" }).click();
}

/** Asks for a link on the sign-in page and returns it from the mail. */
async function askForLink(page: Page, url: string, email: string) {
  const before = grid.mail.mails.length;
  await page.goto(url);
  await expect(page).toHaveURL(/\/account\?callbackUrl=/);
  await fillIn(page, email);
  await page.waitForURL(/verify-request/);
  return grid.link(email, WEB_LINK, before);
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
  `${grid.webUrl}/customer/api-keys${workspace ? `?workspace=${workspace}` : ""}`;

async function createKey(page: Page, label: string) {
  await page.goto(keysPage());
  await page.getByLabel("Label").fill(label);
  await page.getByRole("button", { name: "Create key" }).click();
  const key = await page.getByLabel("Plaintext API key").inputValue();
  expect(key).not.toBe("");
  await expect(page.getByTestId("api-keys-list")).toContainText(label);
  return key;
}

/** From the page that needs a sign-in to the dashboard, with a mail between. */
async function signIn(context: BrowserContext, email: string) {
  const page = await context.newPage();
  await openLink(page, await askForLink(page, `${grid.webUrl}/customer`, email));
  await expect(page).toHaveURL(`${grid.webUrl}/customer`);
  await expect(page.getByTestId("customer-dashboard")).toBeVisible();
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
  const context = await browser.newContext();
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
  await expect(own.getByText("No keys yet")).toBeVisible();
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
  ] as const) {
    const res = await ask(own, method, path, body);
    hasStatus(403, res, `${method} ${path}`);
  }
  hasStatus(403, curl(sessionsOf(first.workspace), second.key));
});

test("the first person comes back as the same user, whatever the capitals", async () => {
  const page = await signIn(await browser.newContext(), FIRST.toUpperCase());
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
  const page = await signIn(await browser.newContext(), AT_THE_API);
  expect(await userId(page)).toBe(fresh.id);
});

// Chromium makes xn-- of the letters, for a person who has the letters there.
// Firefox sends the letters, which only a program can do here.
test("a domain with letters outside ASCII is one person, as every browser sends it", async () => {
  const letters = `kate.${run}@b\u00fccher.example`;
  const asDNS = `kate.${run}@xn--bcher-kva.example`;
  const page = await (await browser.newContext()).newPage();
  const before = grid.mail.mails.length;
  await page.goto(`${grid.webUrl}/customer`);
  await page.getByLabel("Email").pressSequentially(letters);
  expect(await page.getByLabel("Email").inputValue()).toBe(asDNS);
  await page.getByRole("button", { name: "Send magic link" }).click();
  await page.waitForURL(/verify-request/);
  await expect(page.getByRole("heading", { name: "Check your mail" })).toBeVisible();
  await openLink(page, await grid.link(asDNS, WEB_LINK, before));
  await expect(page.getByTestId("customer-dashboard")).toBeVisible();
  const id = await userId(page);

  const again = grid.mail.mails.length;
  expect(await askAsAProgram(grid.web.url, letters)).toBe(200);
  const other = await (await browser.newContext()).newPage();
  await openLink(other, await grid.link(asDNS, WEB_LINK, again));
  await other.goto(`${grid.webUrl}/customer`);
  await expect(other.getByTestId("customer-dashboard")).toBeVisible();
  expect(await userId(other)).toBe(id);
  expect(await workspace(other)).toBe(await workspace(page));
  const kept = await inside("identity", (sql) => sql`SELECT email::text FROM identifiers WHERE user_id = ${id}`);
  expect(kept.map((k) => k.email)).toEqual([letters]);
});

test("a sign-in says what is wrong, and the link works later", async () => {
  const page = await (await browser.newContext()).newPage();
  // Mails that the mail server refuses do not count, however many there were.
  grid.mail.full = true;
  for (let i = 0; i < LINKS_AN_HOUR + 2; i++) {
    expect(await askAsAProgram(grid.web.url, FIRST)).toBe(200);
    await expect.poll(() => grid.web.log(4_000).split("a sign-in link was not sent").length).toBe(i + 2);
  }
  grid.mail.full = false;

  const link = await askForLink(page, `${grid.webUrl}/customer`, FIRST);
  await grid.identity.stop();
  // Nobody could sign in with another link now, so there is none.
  const mails = grid.mail.mails.length;
  await page.goto(`${grid.webUrl}/customer`);
  await fillIn(page, FIRST);
  await expect(page.getByText("could not send you a sign-in link")).toBeVisible();
  expect(grid.mail.mails).toHaveLength(mails);
  await openLink(page, link);
  await expect(page.getByText("The sign-in did not work")).toBeVisible();
  expect(await userId(page)).toBeUndefined();

  await grid.identity.start();
  await openLink(page, link);
  await expect(page.getByTestId("customer-dashboard")).toBeVisible();
  expect(await userId(page)).toBe(first.id);

  // Once only.
  await page.context().clearCookies();
  await openLink(page, link);
  await expect(page.getByText("already used or is too old")).toBeVisible();
});

test("the scripts for a person with two users join them", async () => {
  const page = await signIn(await browser.newContext(), OTHER_ADDRESS);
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

  const again = await signIn(await browser.newContext(), OTHER_ADDRESS);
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
  await again.getByRole("link", { name: "Overview" }).click();
  await expect(again.getByTestId("customer-dashboard")).toBeVisible();
  await expect(again).toHaveURL(`${grid.webUrl}/customer?workspace=${theirs}`);

  // The choice is in the address, and stays there when a sign-in comes between.
  const linked = await (await browser.newContext()).newPage();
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
  const page = await (await browser.newContext()).newPage();
  await page.goto(`${grid.webUrl}/customer`);
  const alert = page.getByRole("alert").filter({ hasText: "Too many sign-in links" });
  await fillIn(page, ADMINISTRATOR);
  await expect(alert).toBeVisible();
  await alert.evaluate((element) => element.setAttribute("data-read", ""));
  await fillIn(page, ADMINISTRATOR);
  await expect(alert).not.toHaveAttribute("data-read");
  expect([mailsTo(), mailsTo("+")]).toEqual([2 * LINKS_AN_HOUR, 2 * LINKS_AN_HOUR]);
  await fillIn(page, OTHER_ADDRESS);
  await page.waitForURL(/verify-request/);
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
  const page = await (await browser.newContext()).newPage();
  await page.goto(await askForLink(page, `${grid.adminUrl}/providers`, ADMINISTRATOR));
  await expect(page).toHaveURL(`${grid.adminUrl}/providers`);
  await expect(page.getByText("another machine")).toBeVisible();
  const { body } = await ask(page, "POST", "/api/v1/providers/list", {});
  await page.getByLabel("Provider UUID").fill(body.providers[0].id.value);
  await page.getByRole("button", { name: "Audit", exact: true }).click();
  await expect(page.getByTestId("audit-status-line")).toHaveAttribute("data-status", "open");
  await page.goto(`${grid.adminUrl}/abuse`);
  await expect(page.getByText("ports.default")).toBeVisible();

  await page.goto(`${grid.adminUrl}/credit`);
  const give = page.getByRole("form", { name: "Give credit" });
  await give.getByLabel("Workspace").fill(first.workspace);
  await give.getByLabel("Amount in GRID").fill("12.5");
  await give.getByLabel("Reason").fill("a trial");
  await give.getByRole("button").click();
  await expect(page.getByRole("region", { name: "Balances" })).toContainText("12.5 GRID");
  const entries = await inside("billing", (sql) => sql`SELECT available, who, why FROM credit_entry`);
  expect([...entries]).toEqual([{ available: "12500000000", who: await userId(page), why: "a trial" }]);

  await inside("billing", async (sql) => {
    await sql`INSERT INTO alarm (kind, reference, text) VALUES ('test', '1', 'Something to look at.')`;
  });
  await page.goto(grid.adminUrl);
  const alarms = page.getByRole("region", { name: "Alarms" });
  await expect(alarms).toContainText("Something to look at.");
  await alarms.getByRole("button", { name: "Close" }).click();
  await expect(alarms).toContainText("No open alarms.");

  // Somebody else sees the same page and gets no mail. Without identity-svc nobody
  // counts, so an administrator gets none either.
  const stranger = await (await browser.newContext()).newPage();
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
    const list = await stranger.request.post(`${grid.adminUrl}/api/v1/providers/list`, { headers, data: {} });
    expect(list.status()).toBe(403);
    const rules = await stranger.request.get(`${grid.adminUrl}/api/v1/admin/abuse-queue`, { headers });
    expect(rules.status()).toBe(403);
  }
});
