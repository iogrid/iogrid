/**
 * "Continue with Google" and "Continue with Apple", from the button through to the console:
 * with the real services, a real browser and a made-up Google and Apple at their own names. So
 * Apple's answer is a form that another site sends, and the cookies are what a browser makes of
 * them. The steps build on each other.
 */
import { type Browser, chromium, expect, type Page, type Request, test } from "@playwright/test";
import postgres from "postgres";

import { type Answer, startIssuers } from "./issuers";
import { type Installation, openLink, startInstallation } from "./services";

test.describe.configure({ mode: "serial" });

type Whose = "Google" | "Apple";
const run = Date.now().toString(36);
const at = (name: string) => `${name}.${run}@example.org`;
const LINK = /http:\/\/localhost:\d+\/api\/auth\/callback\/nodemailer\?[^\s"<>]+/;
const CLOSED = { IOGRID_PRIVATE_BETA: "true" };

let grid: Installation;
let browser: Browser;
let issuers: Awaited<ReturnType<typeof startIssuers>>;

test.beforeAll(async () => {
  test.setTimeout(300_000);
  issuers = await startIssuers();
  browser = await chromium.launch({ args: issuers.browserArgs });
  grid = await startInstallation([]);
  await grid.web.stop();
  await grid.web.start(issuers.env);
});
test.afterEach(async ({}, info) => {
  if (info.status !== info.expectedStatus) console.log(issuers?.problems, grid?.web.log(80), grid?.identity.log());
});
test.afterAll(async () => {
  await browser?.close();
  await grid?.stop();
  issuers?.stop();
});

const newPage = async () => (await browser.newContext({ ignoreHTTPSErrors: true })).newPage();
const session = async (page: Page) => (await (await page.request.get(`${grid.webUrl}/api/auth/session`)).json())?.user;
const buttonOf = (page: Page, whose: Whose) => page.getByRole("button", { name: `Continue with ${whose}` });

async function inside<T>(name: string, fn: (sql: postgres.Sql) => Promise<T>) {
  const sql = postgres(grid.db(name), { max: 1 });
  try {
    return await fn(sql);
  } finally {
    await sql.end();
  }
}
const waysOf = (user: string) =>
  inside("identity", (sql) => sql`SELECT kind::text, subject, email::text, verified FROM identifiers WHERE user_id = ${user} ORDER BY kind::text`);
/** What the website itself has written down about people. */
const people = () => inside("web", (sql) => sql`SELECT name, email FROM "user" ORDER BY email`);
/** What gateway-bff says to somebody who wants to be paid to another wallet. */
const askForWallet = (page: Page) =>
  page.evaluate(async () => {
    const answer = await fetch("/api/v1/provide/earnings/wallet/ask", { method: "POST", headers: { "content-type": "application/json" }, body: '{"wallet":"none"}' });
    return ((await answer.json()) as { code?: string }).code;
  });
const users = async () => (await inside("identity", (sql) => sql`SELECT count(*)::int AS n FROM users`))[0]!.n as number;

/** Presses the button on our page, and the one on theirs. */
async function signIn(page: Page, whose: Whose, answer: Answer) {
  issuers.next = answer;
  await page.goto(`${grid.webUrl}/account?callbackUrl=/builds`);
  await buttonOf(page, whose).click();
  await page.waitForURL(whose === "Google" ? "https://accounts.google.com/**" : "https://appleid.apple.com/**");
  await goOn(page);
}
async function goOn(page: Page) {
  await page.getByRole("button", { name: "Go on" }).click();
  await page.waitForURL((url) => url.origin === grid.webUrl);
}
/** Somebody is signed in, on the page where he wanted to go, and nothing was wrong on the way. */
async function isIn(page: Page, email: string) {
  await expect(page).toHaveURL(`${grid.webUrl}/builds`);
  await expect(page.getByLabel("What is the new key for?")).toBeVisible();
  expect(issuers.problems).toEqual([]);
  const user = await session(page);
  expect(user.email).toBe(email);
  return user as { id: string; name?: string };
}
async function isOut(page: Page, error: string) {
  await expect(page).toHaveURL(`${grid.webUrl}/in?error=${error}`);
  expect(await session(page)).toBeUndefined();
}
async function withLink(page: Page, email: string) {
  const n = grid.mail.mails.length;
  await page.goto(`${grid.webUrl}/account?callbackUrl=/builds`);
  await page.getByLabel("Your mail address").fill(email);
  await page.getByRole("button", { name: "Send me the link" }).click();
  await page.waitForURL(/\/in\?.*type=email/);
  await openLink(page, await grid.link(email, LINK, n));
}

test("the buttons come with the keys, while the website runs", async () => {
  const page = await newPage();
  await page.goto(`${grid.webUrl}/account`);
  await expect(page.getByLabel("Your mail address")).toBeVisible();
  await expect(page.getByText(/Continue with/)).toHaveCount(0);

  issuers.store("Apple");
  await page.reload();
  await expect(buttonOf(page, "Apple")).toBeVisible();
  await expect(buttonOf(page, "Google")).toHaveCount(0);
  issuers.store("Google");
  await page.reload();
  const form = (await page.getByLabel("Your mail address").boundingBox())!;
  const boxes = await Promise.all((["Google", "Apple"] as const).map(async (whose) => (await buttonOf(page, whose).boundingBox())!));
  for (const box of boxes) {
    expect(box.y).toBeGreaterThan(form.y + form.height);
    expect(box).toMatchObject({ width: boxes[0]!.width, height: 44 });
  }
  await expect(page.locator('img[src="/google-g.png"]')).toHaveJSProperty("naturalWidth", 80);
});

const ann = { sub: "001.ann", email: at("ann"), email_verified: "true" };

test("Apple: the form of another site brings somebody new to the page where she wanted to go", async () => {
  const page = await newPage();
  const back = page.waitForRequest((r) => r.method() === "POST" && r.url() === `${grid.webUrl}/api/auth/callback/apple`);
  await signIn(page, "Apple", { claims: { ...ann, email: ann.email.toUpperCase() }, user: { name: { firstName: "Ann", lastName: "Example" }, email: at("somebody.else") } });
  const { id, name } = await isIn(page, ann.email);
  expect(name).toBe("Ann Example");
  expect(await waysOf(id)).toEqual([{ kind: "apple", subject: "001.ann", email: ann.email, verified: true }]);
  expect(await (await back).allHeaders()).toMatchObject({ "sec-fetch-site": "cross-site" });
  // What may come with a form of another site is what this one sign-in needs, and never the session.
  const cookies = await page.context().cookies(grid.webUrl);
  expect(cookies.filter((c) => c.sameSite === "None").map((c) => c.name)).toEqual(["iogrid.callback-url"]);
  expect(cookies.find((c) => c.name.endsWith("session-token"))).toMatchObject({ sameSite: "Lax", httpOnly: true });

  await page.getByLabel("What is the new key for?").fill("a key");
  await page.getByRole("button", { name: "Make a key" }).click();
  await expect(page.getByTestId("api-keys-list")).toContainText("a key");

  // Apple says the name once. In another browser, and with another address, it is the same person.
  const later = await newPage();
  await signIn(later, "Apple", { claims: { ...ann, email_verified: true } });
  expect(await isIn(later, ann.email)).toMatchObject({ id, name: "Ann Example" });
  const moved = await newPage();
  await signIn(moved, "Apple", { claims: { ...ann, email: at("ann.moved") } });
  expect((await isIn(moved, at("ann.moved"))).id).toBe(id);
});

test("Apple: who hides the address has an account all the same", async () => {
  const page = await newPage();
  const relay = `x${run}@relay.example.org`;
  await signIn(page, "Apple", { claims: { sub: "002.eve", email: relay, email_verified: "true", is_private_email: "true" } });
  const { id } = await isIn(page, relay);
  expect(await waysOf(id)).toHaveLength(1);
});

test("one person is one user, whichever way comes first", async () => {
  const ben = { email: at("ben"), email_verified: true };
  const link = await newPage();
  await withLink(link, ben.email);
  const { id } = await isIn(link, ben.email);
  expect(await askForWallet(link)).not.toBe("sign_in_again");
  const [google, apple, again] = [await newPage(), await newPage(), await newPage()];
  await signIn(google, "Google", { claims: { ...ben, sub: "1002", name: "Ben Example" } });
  expect(await isIn(google, ben.email)).toMatchObject({ id, name: "Ben Example" });
  await signIn(apple, "Apple", { claims: { ...ben, sub: "003.ben" } });
  expect((await isIn(apple, ben.email)).id).toBe(id);
  expect((await waysOf(id)).map(({ kind }) => kind)).toEqual(["apple", "google", "magic_link"]);
  // Whoever sits at a browser that is signed in there gets in so far, and not to the money.
  for (const page of [google, apple]) expect(await askForWallet(page)).toBe("sign_in_again");

  // Google first, then a link.
  const kim = { sub: "1004", email: at("kim"), email_verified: true };
  await signIn(again, "Google", { claims: kim });
  const first = await isIn(again, kim.email);
  await again.context().clearCookies();
  await withLink(again, kim.email);
  expect((await isIn(again, kim.email)).id).toBe(first.id);

  // Another account of the same provider that has the address now may be another person.
  for (const whose of ["Google", "Apple"] as const) {
    const other = await newPage();
    await signIn(other, whose, { claims: { ...ben, sub: "999.other" } });
    await isOut(other, "AccessDenied");
    await expect(other.getByRole("alert").first()).toContainText("Use another way to sign in");
  }
});

test("Google: an address that Google does not run signs nobody in, and he reads what helps", async () => {
  const before = [await users(), await people()];
  const page = await newPage();
  await signIn(page, "Google", { claims: { sub: "1005", email: ann.email, email_verified: true, hd: undefined, name: "Somebody Else" } });
  await isOut(page, "AddressNotAtGoogle");
  await expect(page.getByText("sign in with the mail that we send you")).toBeVisible();
  await expect(page.getByLabel("Your mail address")).toBeVisible();
  expect([await users(), await people()]).toEqual(before);
});

test("an account that somebody has removed does not come back by its address", async () => {
  const sue = { sub: "1006", email: at("sue"), email_verified: true };
  const page = await newPage();
  await signIn(page, "Google", { claims: sue });
  const { id } = await isIn(page, sue.email);
  await page.context().clearCookies();
  await withLink(page, sue.email);
  expect((await isIn(page, sue.email)).id).toBe(id);
  await page.goto(`${grid.webUrl}/account/identifiers`);
  const google = page.locator("section", { has: page.getByRole("heading", { name: "How I sign in" }) }).getByRole("listitem").filter({ hasText: /google/i });
  await google.getByRole("button", { name: "Remove" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Remove" }).click();
  await expect(google).toHaveCount(0);

  const other = await newPage();
  await signIn(other, "Google", { claims: sue });
  await isOut(other, "AccessDenied");
  await expect(other.getByRole("alert").first()).toContainText("Use another way to sign in");
  await withLink(other, sue.email);
  expect((await isIn(other, sue.email)).id).toBe(id);
  expect((await waysOf(id)).map(({ kind }) => kind)).toEqual(["magic_link"]);
});

test("nobody gets in with an answer that is not in order", async () => {
  test.setTimeout(180_000);
  const before = await users();
  const good = { sub: "666", email: ann.email, email_verified: true };
  const old = { iat: Math.floor(Date.now() / 1_000) - 7_200, exp: Math.floor(Date.now() / 1_000) - 3_600 };
  // Each with what the log says about it: refused for another reason would prove nothing.
  const bad: [string, string, Answer, string][] = [
    ["a token that somebody else has signed", "signature verification failed", { claims: good, forged: true }, "Configuration"],
    ["a token for somebody else", 'unexpected JWT "aud"', { claims: { ...good, aud: "org.example.other" } }, "Configuration"],
    ["a token of somebody else", 'unexpected JWT "iss"', { claims: { ...good, iss: "https://issuer.example" } }, "Configuration"],
    ["a token that is too old", 'unexpected JWT "exp"', { claims: { ...good, ...old } }, "Configuration"],
    ["an address that is not verified", "AccessDenied", { claims: { ...good, email_verified: false } }, "AccessDenied"],
    ["an address about which nothing is said", "AccessDenied", { claims: { ...good, email_verified: undefined } }, "AccessDenied"],
    ["no address", "AccessDenied", { claims: { sub: "666" } }, "AccessDenied"],
  ];
  const refused = async (what: string, page: Page, why: string, error: string, from: number) => {
    await expect(page, what).toHaveURL(`${grid.webUrl}/in?error=${error}`);
    expect(await session(page), what).toBeUndefined();
    await expect.poll(() => grid.web.log(10_000).slice(from), { message: what }).toContain(why);
  };
  const log = () => grid.web.log(10_000).length;
  for (const whose of ["Google", "Apple"] as const) {
    for (const [what, why, answer, error] of bad) {
      const page = await newPage();
      const from = log();
      await signIn(page, whose, answer);
      await refused(`${whose}: ${what}`, page, why, error, from);
      await page.context().close();
    }
  }
  const page = await newPage();
  for (const [what, why, answer] of [
    ["the word of Apple is no as text", "AccessDenied", { claims: { ...good, email_verified: "false" } }],
    ["he has said no there", "user_cancelled_authorize", { claims: {}, error: "user_cancelled_authorize" }],
    ["a token from an earlier sign-in", 'unexpected ID Token "nonce"', { claims: { ...good, nonce: "an earlier one" } }],
  ] as [string, string, Answer][]) {
    const from = log();
    await signIn(page, "Apple", answer);
    await refused(what, page, why, new URL(page.url()).searchParams.get("error") ?? "none", from);
  }

  // Her answer once more: in her own browser, in the one of a victim, and in one that has just asked itself.
  const ours = await newPage();
  await signIn(ours, "Apple", { claims: ann });
  await isIn(ours, ann.email);
  await ours.context().clearCookies({ name: /session-token/ });
  const asking = await newPage();
  await asking.goto(`${grid.webUrl}/account`);
  const form = issuers.form;
  await buttonOf(asking, "Apple").click();
  await asking.waitForURL("https://appleid.apple.com/**");
  issuers.form = form;
  for (const [what, replayed, why] of [
    ["again in her browser", ours, "state value could not be parsed"],
    ["in another browser", await newPage(), "state value could not be parsed"],
    ["in one that waits for its own answer", asking, 'unexpected "state" response parameter value'],
  ] as const) {
    const from = log();
    await replayed.goto("https://appleid.apple.com/again");
    await goOn(replayed);
    await refused(what, replayed, why, "Configuration", from);
  }
  expect(issuers.problems).toEqual([]);
  expect(await users()).toBe(before);
});

test("while ioGrid is closed only the invited come in, and who hides the address reads what to do", async () => {
  await grid.identity.stop();
  await grid.identity.start(CLOSED);
  const invited = (...args: string[]) => grid.identity.run([grid.identity.command.file, "invited", ...args], CLOSED);
  invited("add", at("ben"), at("zoe"));
  await grid.web.stop();
  await grid.web.start({ ...issuers.env, ...CLOSED });
  const before = [await users(), await people()];

  for (const whose of ["Google", "Apple"] as const) {
    const stranger = await newPage();
    await signIn(stranger, whose, { claims: { sub: "777", email: at("stranger"), email_verified: true, name: "A Stranger" } });
    await isOut(stranger, "AccessDenied");
    await expect(stranger.getByText("Use the address of your invitation")).toBeVisible();
    // Who was known before is no different.
    const known = await newPage();
    await signIn(known, whose, whose === "Google" ? { claims: { sub: "1004", email: at("kim"), email_verified: true } } : { claims: ann });
    await isOut(known, "AccessDenied");
    const page = await newPage();
    await signIn(page, whose, { claims: { sub: whose === "Google" ? "1002" : "003.ben", email: at("ben"), email_verified: true } });
    await isIn(page, at("ben"));
  }

  // Zoe is invited, and Apple does not say that it is her.
  const zoe = await newPage();
  await signIn(zoe, "Apple", { claims: { sub: "004.zoe", email: `z${run}@relay.example.org`, email_verified: "true", is_private_email: "true" }, user: { name: { firstName: "Zoe", lastName: "Example" } } });
  await isOut(zoe, "HiddenAddress");
  await expect(zoe.getByText("Type the address of your invitation below")).toBeVisible();

  // Also when nobody can say who is invited.
  await grid.identity.stop();
  const early = await newPage();
  await signIn(early, "Google", { claims: { sub: "778", email: at("early"), email_verified: true, name: "Too Early" } });
  await isOut(early, "Configuration");
  await grid.identity.start(CLOSED);

  // Of whoever was refused nothing is written down, neither here nor there.
  expect([await users(), await people()]).toEqual(before);
  await withLink(zoe, at("zoe"));
  await isIn(zoe, at("zoe"));
});

test("without the keys the buttons are gone, and everybody can still sign in", async () => {
  issuers.remove("Apple");
  issuers.remove("Google");
  const page = await newPage();
  await page.goto(`${grid.webUrl}/account`);
  await expect(page.getByLabel("Your mail address")).toBeVisible();
  await expect(page.getByText(/Continue with/)).toHaveCount(0);
  await withLink(page, at("ben"));
  await isIn(page, at("ben"));
});

// The page where one person types the keys in, instead of an operator who stores them as files.
test.describe("the page for the keys", () => {
  const KEYS = "/account/sign-in-keys";
  const PHONE = { width: 390, height: 844 };
  const stored = () => inside("web", async (sql) => {
    const [table] = await sql`SELECT to_regclass('sign_in_key') IS NOT NULL AS yes`;
    return table!.yes ? await sql`SELECT name, sealed, stored_at FROM sign_in_key ORDER BY name` : [];
  });
  const part = (page: Page, whose: Whose) => page.getByRole("region", { name: whose });
  const alert = (page: Page, whose: Whose) => part(page, whose).getByRole("alert");
  const send = (page: Page, whose: Whose) => part(page, whose).getByRole("button", { name: "Store" }).click();
  async function typeGoogle(page: Page, clientSecret = issuers.files.Google["google-client-secret"]) {
    await page.getByLabel("Client ID").fill(issuers.files.Google["google-client-id"]);
    await page.getByLabel("Client secret").fill(clientSecret);
    await send(page, "Google");
  }
  /** As the Files app of an iPhone hands it over: nobody knows its type. */
  const p8 = (content = issuers.files.Apple["apple-key.p8"]) => ({ name: "AuthKey_KEY0000001.p8", mimeType: "", buffer: Buffer.from(content) });
  /** What a page says to somebody for whom it is not there: the status and all of its words. */
  async function sees(page: Page, path = KEYS) {
    const answer = await page.goto(`${grid.webUrl}${path}`);
    const body = page.locator("body");
    // The answer can be there before its words are.
    await expect(body).toHaveText(/\S/, { useInnerText: true });
    return [answer!.status(), await body.innerText()];
  }
  let none: Awaited<ReturnType<typeof sees>>;

  let ben: Page;
  let zoe: Page;
  let his: string;
  /** What his browser sent when he stored the values of Google, sent once more by `page`. */
  let sent: Request;
  async function again(page: Page) {
    const { "next-action": action, "content-type": type } = await sent.allHeaders();
    const answer = await page.request.post(`${grid.webUrl}${KEYS}`, {
      headers: { "next-action": action!, "content-type": type!, origin: grid.webUrl },
      data: sent.postDataBuffer()!,
      maxRedirects: 0,
    });
    return answer.status();
  }
  const secrets = () => [...Object.values(issuers.files.Google), issuers.files.Apple["apple-key.p8"].split("\n")[1]!];

  test("is there for one person only, who has signed in just now with a mail", async () => {
    [ben, zoe] = [await newPage(), await newPage()];
    await ben.setViewportSize(PHONE);
    await withLink(ben, at("ben"));
    his = (await isIn(ben, at("ben"))).id;
    await withLink(zoe, at("zoe"));
    await isIn(zoe, at("zoe"));
    none = await sees(ben, "/account/there-is-no-such-page");
    expect(none[0]).toBe(404);
    expect(await sees(ben), "off, as it comes").toEqual(none);

    await grid.web.stop();
    await grid.web.start({ ...issuers.env, ...CLOSED, IOGRID_SIGN_IN_SETUP_BY: his });
    // At the top stands the first letter of whoever is in: compared is with what she sees of a page that is not there.
    expect(await sees(zoe), "somebody else").toEqual(await sees(zoe, "/account/there-is-no-such-page"));
    const nobody = await newPage();
    await nobody.goto(`${grid.webUrl}${KEYS}`);
    await expect(nobody).toHaveURL(/\/in\?to=/); // as every page of an account, there or not

    await ben.goto(`${grid.webUrl}${KEYS}`);
    await expect(ben.getByRole("heading", { name: "Connect Google and Apple" })).toBeVisible();
    expect(await ben.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(PHONE.width);
    for (const field of await ben.locator("form input:not([type=hidden])").all()) {
      expect(await field.evaluate((e) => getComputedStyle(e).fontSize)).toBe("16px");
    }
  });

  test("Google: what is wrong is said, what is right is stored, and its button works", async () => {
    await typeGoogle(ben, "********");
    await expect(alert(ben, "Google")).toContainText("This is not the whole Client secret");
    await expect(ben.getByLabel("Client ID")).toHaveValue(issuers.files.Google["google-client-id"]); // not to type again
    expect(await stored()).toEqual([]);

    const request = ben.waitForRequest((r) => r.method() === "POST" && r.url().endsWith(KEYS));
    await typeGoogle(ben);
    await expect(part(ben, "Google").getByRole("status")).toContainText("Stored, ");
    await expect(ben.getByLabel("Client secret")).toHaveValue("");
    expect((await stored()).map(({ name }) => name)).toEqual(["google"]);

    // The same request of somebody else, and of somebody who is not signed in.
    sent = await request;
    let before = await stored();
    expect(await again(zoe)).toBe(404);
    expect(await again(await newPage())).toBe(307); // to the sign-in
    expect(await stored()).toEqual(before);
    expect(await again(ben)).toBe(200); // so it was the person that made the difference
    expect(await stored()).not.toEqual(before);
    before = await stored();

    // With his account at Google he is in, and that is no proof of just now.
    const google = await newPage();
    await signIn(google, "Google", { claims: { sub: "1002", email: at("ben"), email_verified: true } });
    expect((await isIn(google, at("ben"))).id).toBe(his);
    await google.goto(`${grid.webUrl}${KEYS}`);
    await expect(google.getByText("Please sign in again first")).toBeVisible();
    await expect(google.getByRole("textbox")).toHaveCount(0);
    // Nor when the page was open before.
    const mine = await ben.context().cookies();
    await ben.context().clearCookies();
    await ben.context().addCookies(await google.context().cookies());
    await part(ben, "Google").getByText("type it in again").click();
    await typeGoogle(ben);
    await expect(alert(ben, "Google")).toContainText("Nothing was stored. Sign in again");
    expect(await stored()).toEqual(before);
    await ben.context().clearCookies();
    await ben.context().addCookies(mine);
  });

  test("Apple: the file and three names from a phone; then the page is gone, for him too", async () => {
    await ben.goto(`${grid.webUrl}${KEYS}`);
    const file = ben.getByLabel("The file from Apple");
    await file.setInputFiles({ name: "IMG_0001.HEIC", mimeType: "image/heic", buffer: Buffer.alloc(900_000) });
    await ben.getByLabel("Services ID").fill(issuers.files.Apple["apple-services-id"]);
    await ben.getByLabel("Key ID").fill("KEY0000001");
    await ben.getByLabel("Team ID").fill("team000001");
    let posts = 0;
    ben.on("request", (r) => void (posts += Number(r.method() === "POST" && r.url().endsWith(KEYS))));
    await send(ben, "Apple");
    await expect(alert(ben, "Apple")).toContainText("This is not the file from Apple");
    expect(posts, "a photo does not leave the phone").toBe(0);

    await ben.getByLabel("Key ID").fill("");
    await file.setInputFiles(p8("no key"));
    await expect(ben.getByLabel("Key ID")).toHaveValue("KEY0000001"); // from the name of the file
    await send(ben, "Apple");
    await expect(alert(ben, "Apple")).toContainText("This is not the file from Apple");
    expect(await stored()).toHaveLength(1);

    await file.setInputFiles(p8());
    await send(ben, "Apple");
    await expect(part(ben, "Apple").getByRole("status")).toContainText(/Stored, .*Key ID KEY0000001\..*this page is closed now/);
    await expect(ben.getByText("type it in again")).toHaveCount(0);
    const rows = await stored();
    expect(rows.map(({ name }) => name)).toEqual(["apple", "google"]);
    expect(await again(ben)).toBe(404);
    expect(await stored()).toEqual(rows);
    expect(await sees(ben)).toEqual(none);

    // Nothing of it lies open in the database, and nothing at all is in the log.
    for (const secret of secrets()) {
      expect(JSON.stringify(rows)).not.toContain(secret);
      expect(grid.web.log(10_000)).not.toContain(secret);
    }
    expect(grid.web.log(10_000)).toContain("the keys of apple were stored");
  });

  test("another replica has them too, and an operator can open the page again", async () => {
    await grid.web.stop();
    await grid.web.start({ ...issuers.env, ...CLOSED, IOGRID_SIGN_IN_SETUP_BY: his });
    const apple = await newPage();
    await signIn(apple, "Apple", { claims: { sub: "003.ben", email: at("ben"), email_verified: true } });
    expect((await isIn(apple, at("ben"))).id).toBe(his);

    await inside("web", (sql) => sql`DELETE FROM sign_in_key WHERE name = 'apple'`);
    await ben.context().clearCookies();
    await withLink(ben, at("ben"));
    await ben.goto(`${grid.webUrl}${KEYS}`);
    await expect(part(ben, "Google").getByRole("status")).toContainText("Stored, ");
    await expect(ben.getByLabel("The file from Apple")).toBeVisible();

    // With another AUTH_SECRET nobody can read them, so they are as good as not there.
    await inside("web", (sql) => sql`UPDATE sign_in_key SET sealed = ${"a.b.c"}`);
    await ben.reload();
    await expect(ben.getByRole("status")).toHaveCount(0);
    await ben.goto(`${grid.webUrl}/account`);
    await expect(ben.getByRole("heading", { name: "How I sign in" })).toBeVisible();
  });
});
