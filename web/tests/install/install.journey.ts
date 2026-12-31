/**
 * What somebody sees who opens an install link (ADR 0005, section 6), on the phone that the app is
 * for and elsewhere, for each state of the link. The server is the real one, so its words are too;
 * only the machine that builds is a stand-in (stage.ts). The browser is Chromium with the size of a
 * small iPhone, so what Android itself asks after the download is not in here.
 */
import { execFile } from "node:child_process";
import { copyFileSync, mkdirSync, readFileSync, renameSync } from "node:fs";
import path from "node:path";
import { promisify } from "node:util";

import AxeBuilder from "@axe-core/playwright";
import { devices, expect, test, type Browser, type BrowserContextOptions, type Page } from "@playwright/test";

import { startStage, type Stage } from "./stage";
import { followsTheDevice } from "../look";

const { viewport, userAgent, deviceScaleFactor } = devices["iPhone SE (3rd gen)"];
const IPHONE = { viewport, userAgent, deviceScaleFactor, isMobile: true, hasTouch: true };
const ANDROID = { ...IPHONE, userAgent: devices["Pixel 7"].userAgent };
const COMPUTER = { viewport: { width: 1280, height: 900 } };

const OVER = "This link no longer works.";
const NOT_WHOLE = "This link is not whole.";

let stage: Stage;
test.beforeAll(async () => {
  test.setTimeout(300_000);
  stage = await startStage();
});
test.afterAll(() => stage?.stop());
test.beforeEach(() => {
  stage.front.builds = "pass";
  stage.front.seen.length = 0;
  stage.knowsMacs(true);
});
// eslint-disable-next-line no-empty-pattern
test.afterEach(({}, info) => {
  if (info.status !== info.expectedStatus) console.log(stage?.log());
});

/** Everything that the page must never do is looked at during the whole visit. */
async function visitor(browser: Browser, options: BrowserContextOptions = IPHONE) {
  const context = await browser.newContext({ timezoneId: "Asia/Muscat", ...options });
  await followsTheDevice(context);
  const page = await context.newPage();
  const wrong: string[] = [];
  page.on("pageerror", (e) => wrong.push(`error: ${e.message}`));
  page.on("console", (m) => {
    // Chromium itself says each answer that is no 200, and each call that got none.
    if (m.text().startsWith("Failed to load resource")) return;
    if (["error", "warning"].includes(m.type())) wrong.push(`${m.type()}: ${m.text()}`);
  });
  page.on("request", (r) => {
    const { origin, pathname, hash } = new URL(r.url());
    if (![stage.site, stage.outside].includes(origin) || pathname.startsWith("/_m/") || (hash && !r.isNavigationRequest())) wrong.push(`asked ${r.url()}`);
  });
  await page.addInitScript(() => {
    const moved: string[] = [];
    new PerformanceObserver((l) => {
      for (const e of l.getEntries() as (PerformanceEntry & { value: number; sources?: { node?: Element }[] })[]) {
        moved.push(`${e.value} ${e.sources?.map((s) => s.node?.textContent?.slice(0, 40))}`);
      }
    }).observe({ type: "layout-shift", buffered: true });
    Object.assign(window, { moved: () => moved });
  });
  return { context, page, wrong };
}

/** What has the focus, and the line around it where the system sets the colours: there are no shadows then. */
const focused = (page: Page) =>
  page.evaluate(() => {
    const e = document.activeElement!;
    const { outlineStyle, outlineWidth } = getComputedStyle(e);
    return `${e.getAttribute("aria-label") ?? e.textContent}: ${outlineStyle} ${outlineWidth}`;
  });

/** What has moved on the page by itself since it was opened. */
const moved = (page: Page) => page.evaluate(() => (window as unknown as { moved: () => string[] }).moved());
const text = async (page: Page) => (await page.getByRole("main").innerText()).replace(/\s+/g, " ").trim();

/**
 * A picture of the whole page for a person to look at, in the folder INSTALL_PICTURES. Not with
 * `fullPage`: with that Chromium takes a phone for a computer with a mouse while it draws.
 */
async function keep(page: Page, name: string) {
  const folder = process.env.INSTALL_PICTURES;
  if (!folder) return;
  const size = page.viewportSize()!;
  await page.setViewportSize({ width: size.width, height: Math.max(size.height, await page.evaluate(() => document.documentElement.scrollHeight)) });
  await page.screenshot({ path: path.join(folder, `${name}.png`) });
  await page.setViewportSize(size);
}

/**
 * In the light and in the dark: what a machine finds of WCAG 2.2 AA, the size of all that one
 * presses, and that the text can be twice as large.
 */
async function looksRight(page: Page, name: string) {
  for (const colorScheme of ["light", "dark"] as const) {
    await page.emulateMedia({ colorScheme, reducedMotion: "reduce" });
    await page.waitForTimeout(400); // the colours go over into each other
    await keep(page, `${name}-${colorScheme}`);
    const { violations } = await new AxeBuilder({ page })
      .setLegacyMode()
      .withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa", "best-practice"])
      .analyze();
    expect(violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target).join(", ")}`), `${name}, ${colorScheme}`).toEqual([]);
  }
  const small = await page.locator("a:visible, button:visible, input:visible").evaluateAll((all) =>
    all.flatMap((e) => {
      const { width, height } = e.getBoundingClientRect();
      return width < 44 || height < 44 ? [`${e.textContent || e.getAttribute("aria-label")}: ${width} x ${height}`] : [];
    }),
  );
  expect(small, `${name}: too small for a finger`).toEqual([]);
  const wider = await page.evaluate(() => {
    const { style, scrollWidth } = document.documentElement;
    style.fontSize = "200%";
    const large = document.documentElement.scrollWidth;
    style.fontSize = "";
    return { normal: scrollWidth, large, room: window.innerWidth };
  });
  expect([wider.normal <= wider.room, wider.large <= wider.room], `${name}: ${JSON.stringify(wider)}`).toEqual([true, true]);
}

test("an own app, on the iPhone of whoever has built it", async ({ browser }) => {
  const link = await stage.link("My Demo", "org.example.own", { megabytes: 3 });
  const { context, page, wrong } = await visitor(browser);
  await context.grantPermissions(["clipboard-read", "clipboard-write"], { origin: stage.site });
  stage.front.builds = "slow"; // so that there is something to see before the answer
  const answer = (await page.goto(link.url))!;

  const head = answer.headers();
  expect(head["content-security-policy"]).toContain(`connect-src ${stage.outside};`);
  expect(head["content-security-policy"]).toContain("frame-ancestors 'none'");
  expect([head["referrer-policy"], head["cache-control"]]).toEqual(["no-referrer", expect.stringContaining("no-store")]);

  await expect(page.getByRole("heading", { level: 1 })).toHaveText("Your app is ready for your phone");
  await expect(page.getByText("The link is good. To look at it here does not use it up.")).toBeVisible();
  const until = link.until.toLocaleString("en-GB", { timeZone: "Asia/Muscat", weekday: "long", day: "numeric", month: "long", hour: "2-digit", minute: "2-digit" });
  const said = await text(page);
  for (const part of [
    "App My Demo Size 3.0 MB Needs iOS 17.0 or later",
    `The app that installs it is not out yet. Keep this link: it is good until ${until}.`,
    "Copy the link, so that you find it again.",
  ]) expect(said).toContain(part);
  expect(said).not.toMatch(/not an iPhone|camera/);
  expect(await moved(page), "nothing jumps").toEqual([]);
  await looksRight(page, "good-own");

  await page.getByRole("button", { name: "Copy the link" }).click();
  await expect(page.getByText("The link is copied.")).toBeVisible();
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(link.url);

  stage.front.builds = "pass";
  await page.reload();
  await expect(page.getByText("My Demo")).toBeVisible();
  expect(page.url()).toBe(link.url);

  // Nobody on the way has seen the reference, and nothing has used the link up.
  expect(stage.front.seen.filter((r) => r.includes("/v1/install-links/lookup")).length).toBeGreaterThanOrEqual(2);
  expect(stage.front.seen.filter((r) => r.includes(link.reference) || r.includes('"referer"') || r.includes("POST /v1/installs"))).toEqual([]);
  expect(stage.builds.log(1000) + stage.web.log(1000)).not.toContain(link.reference);
  expect(await link.use()).toBe(201);

  // He comes back from the app that installs.
  await page.evaluate(() => document.dispatchEvent(new Event("visibilitychange")));
  await expect(page.getByRole("heading", { name: OVER })).toBeVisible();
  expect(wrong).toEqual([]);
  await context.close();
});

test("an app of somebody else has its own address and its own words", async ({ browser }) => {
  const link = await stage.link("Their Demo", "org.example.shared");
  const url = await link.share();
  const { context, page, wrong } = await visitor(browser);
  await page.goto(url);
  await expect(page.getByText("Their Demo")).toBeVisible();
  expect(await text(page)).toMatch(/^Somebody shares an app with you This link brings an app of somebody else .* Install it only if you know who sent it to you\. We have checked neither who that is nor the app, whatever its name says\./);
  expect(await moved(page)).toEqual([]);
  await looksRight(page, "good-shared");

  // The other address does not make it his own.
  await page.goto("about:blank");
  await page.goto(link.url);
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("Somebody shares an app with you");
  await link.expire();
  await page.evaluate(() => document.dispatchEvent(new Event("visibilitychange")));
  const over = `${OVER} It was used already, or its time is over. Ask whoever sent it to you for a new one.`;
  await expect.poll(() => text(page)).toBe(over);
  await page.reload();
  await expect.poll(() => text(page), "after a reload").toBe(over);
  expect(wrong).toEqual([]);
  await context.close();
});

test("a link that is over says why, leaves the address, and says it again after a reload", async ({ browser }) => {
  test.setTimeout(240_000);
  const own = "You get a new one on the page of your app: tap “Install on this iPhone” there once more.";
  const theirs = "Ask whoever sent it to you for a new one.";
  const gone = "It was used already, or its time is over.";
  const notWhole =
    "A part of it got lost on the way. Go back to where you found it and open it there again, or ask for it once more in another way, such as by mail.";

  const used = await stage.link("My Demo", "org.example.used");
  await used.use();
  const expired = await stage.link("My Demo", "org.example.expired");
  await expired.expire();
  const replaced = await stage.link("My Demo", "org.example.replaced");
  await stage.link("My Demo", "org.example.replaced", { version: "2.0" });
  const takenBack = await stage.link("My Demo", "org.example.back");
  await takenBack.takeBack();
  const shared = await stage.link("My Demo", "org.example.shared-used");
  await shared.expire();
  const other = `${stage.site}/install/b#${(used.reference.startsWith("A") ? "B" : "A") + used.reference.slice(1)}`;

  const { context, page, wrong } = await visitor(browser);
  for (const [name, url, words] of [
    ["used", used.url, `${OVER} ${gone} ${own}`],
    ["expired", expired.url, `${OVER} ${gone} ${own}`],
    ["expired-shared", await shared.share(), `${OVER} ${gone} ${theirs}`],
    ["replaced", replaced.url, `There is a newer version. This link belongs to an older one. ${own}`],
    ["taken-back", takenBack.url, `${OVER} It was taken back.`],
    ["unknown", other, `${NOT_WHOLE} ${notWhole}`],
    ["cut", used.url.slice(0, -1), `${NOT_WHOLE} ${notWhole}`],
    ["no-reference", `${stage.site}/install/b`, `${NOT_WHOLE} ${notWhole}`],
  ] as const) {
    await page.goto("about:blank");
    await page.goto(url);
    await expect.poll(() => text(page), name).toBe(words);
    await expect(page.getByRole("heading", { level: 1 })).toBeFocused();
    expect(page.url(), name).toBe(`${stage.site}${new URL(url).pathname}`);
    await looksRight(page, name);
    await page.reload();
    await expect.poll(() => text(page), `${name}, after a reload`).toBe(words);
    expect(page.url(), `${name}, after a reload`).toBe(`${stage.site}${new URL(url).pathname}`);
  }
  expect(wrong).toEqual([]);
  await context.close();
});

test("an app for Android comes as a file, with each step that the phone asks for", async ({ browser }) => {
  const link = await stage.android("My Shop", "com.example.shop", { megabytes: 3 });
  const { context, page, wrong } = await visitor(browser, ANDROID);
  stage.front.builds = "slow";
  await page.goto(link.url);
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("Your app is ready for your phone");
  await expect(page.getByText("My Shop")).toBeVisible();
  const until = link.until.toLocaleString("en-GB", { timeZone: "Asia/Muscat", weekday: "long", day: "numeric", month: "long", hour: "2-digit", minute: "2-digit" });
  const said = await text(page);
  for (const part of [
    "App My Shop Size 3.0 MB Needs Android 8.0 or later",
    `Keep this link until you have the app: it is good until ${until}. It gives the app five times.`,
    "The app can ask you for: your camera. You say yes or no when it does.",
    "Tap “Get the app”.", "Open the file.", "Only the first time: allow your browser to install.", "Tap “Install”, or “Update” if you have the app already.", "Tap “Open”.",
  ]) expect(said).toContain(part);
  expect(said).not.toMatch(/iPhone|iOS|Read this first|not out yet/);
  expect(await moved(page), "nothing jumps").toEqual([]);
  for (const more of await page.locator("summary").all()) await more.click();
  await looksRight(page, "android");

  stage.front.builds = "pass";
  const get = page.getByRole("button", { name: "Get the app" });
  const [file] = await Promise.all([page.waitForEvent("download"), get.click()]);
  expect(file.suggestedFilename()).toBe("My-Shop.apk");
  expect(readFileSync(await file.path()).equals(link.file), "each byte is that of its maker").toBe(true);
  await expect(page.getByRole("status").filter({ hasText: "Your browser gets the file now. Go on with step 2." })).toBeVisible();
  expect(page.url()).toBe(link.url);

  // What the browser does after a cut: it asks for the rest.
  const address = file.url();
  expect(new URL(address).origin).toBe(stage.outside);
  const rest = await context.request.get(address, { headers: { range: "bytes=1000000-" } });
  expect([rest.status(), rest.headers()["content-type"], link.file.subarray(1_000_000).equals(await rest.body())]).toEqual([206, "application/vnd.android.package-archive", true]);

  // Nobody on the way has seen the link, and the address of the file, which has to be there, is in no log.
  const secret = new URL(address).pathname.split("/")[3]!;
  expect(secret).toHaveLength(43);
  expect(stage.front.seen.filter((r) => r.includes(link.reference) || r.includes('"referer"') || r.includes("POST /v1/installs"))).toEqual([]);
  for (const s of [link.reference, secret]) expect(stage.builds.log(1000) + stage.web.log(1000)).not.toContain(s);

  // Four more, and the link is over. The steps stay for whoever is in the middle of them.
  for (let i = 0; i < 4; i++) await Promise.all([page.waitForEvent("download"), get.click()]);
  await page.evaluate(() => document.dispatchEvent(new Event("visibilitychange")));
  await page.waitForTimeout(500);
  await expect(page.getByText("Open the file.")).toBeVisible();
  await get.click();
  const over = `${OVER} It was used already, or its time is over. Make a new one in the same way as this one. Do you have the file of the app already? Then you need no link any more: open it, it is in your downloads.`;
  await expect.poll(() => text(page)).toBe(over);
  await page.reload();
  await expect.poll(() => text(page), "after a reload").toBe(over);
  await looksRight(page, "android-over");
  expect(wrong).toEqual([]);
  await context.close();
});

// With Google's own tools where they are (ANDROID_HOME), else with an app that is signed already.
test("the commands of the guide sign an app for Android, send it back and get its link", async ({ browser }) => {
  const guide = readFileSync(path.join(__dirname, "../../../docs/how-to/build-an-android-app.md"), "utf8");
  const { id, folder } = await stage.unsigned("My Shop", "com.example.guide");
  const run = async (word: string, more = "") => {
    const commands = [...guide.matchAll(/^```bash\n([^]*?)\n```/gm)].map((m) => m[1]!).filter((c) => c.includes(word));
    expect(commands, word).toHaveLength(1);
    const env = { ...process.env, BUILD_ID: id, IOGRID_API_KEY: stage.apiKey, KEYSTORE_PASSWORD: "throwaway" };
    const script = commands[0]!.replaceAll("https://build.iogrid.org", stage.builds.url) + more;
    return (await promisify(execFile)("bash", ["-euo", "pipefail", "-c", script], { cwd: folder, env })).stdout;
  };
  const file = (name: string) => path.join(folder, name);
  if (process.env.ANDROID_HOME) {
    mkdirSync(file("iogrid-results"));
    renameSync(file("unsigned.apk"), file("iogrid-results/app-release-unsigned.apk"));
    await run("keytool", " -storepass throwaway -dname CN=Example");
    await run("apksigner");
  } else {
    copyFileSync(file("signed.apk"), file("app-release.apk"));
  }
  const link = /"link": ?"([^"]+)"/.exec(await run("/install-links"))![1]!;

  const { context, page } = await visitor(browser, ANDROID);
  await page.goto(link);
  const [got] = await Promise.all([page.waitForEvent("download"), page.getByRole("button", { name: "Get the app" }).click()]);
  expect(readFileSync(await got.path()).equals(readFileSync(file("app-release.apk")))).toBe(true);
  await context.close();
});

test("a test version for Android says first what it is, also to somebody else", async ({ browser }) => {
  const link = await stage.android("Their Shop", "com.example.test", { test: true });
  const { context, page, wrong } = await visitor(browser, ANDROID);
  await page.goto(await link.share());
  await expect(page.getByRole("heading", { name: "Read this first" })).toBeVisible();
  const said = await text(page);
  for (const part of ["Somebody shares an app with you", "It is a test version, signed with a key for tests.", "It is open for testing:", "It was made for an older Android."]) expect(said).toContain(part);
  expect(said.indexOf("Read this first")).toBeLessThan(said.indexOf("Get the app"));
  await looksRight(page, "android-test-version");

  // The service is away: the page says so, and the next tap works.
  stage.front.builds = "cut";
  const get = page.getByRole("button", { name: "Get the app" });
  await get.click();
  await expect(page.getByText("We do not reach our service. Look at your connection, and tap once more.")).toBeVisible();
  stage.front.builds = "pass";
  await Promise.all([page.waitForEvent("download"), get.click()]);

  // With the keys alone, in the order of the page, and with a line that one sees.
  await page.reload();
  await expect(get).toBeVisible();
  await page.emulateMedia({ forcedColors: "active" });
  const stops: string[] = [];
  for (let i = 0; i < 6; i++) {
    await page.keyboard.press("Tab");
    stops.push(await focused(page));
  }
  expect(stops.join()).toMatch(/^ioGrid home: solid 2px,.* theme: solid 2px,Get the app: solid 2px,It does not work: \w+ \d+px,More about this app: \w+ \d+px,Copy the link: solid 2px$/);
  expect(wrong.filter((w) => !w.includes("CORS policy"))).toEqual([]);
  await context.close();
});

test("an app for Android is not for an iPhone, and a computer sends it on", async ({ browser }) => {
  const link = await stage.android("My Shop", "com.example.elsewhere");
  for (const [name, device, words] of [
    ["iphone", IPHONE, "This is not an Android phone. Open this link on your Android phone: copy it here, and send it there."],
    ["computer", COMPUTER, "Open this link on your phone: point its camera at this code."],
  ] as const) {
    const { context, page, wrong } = await visitor(browser, device);
    await page.goto(link.url);
    await expect(page.getByText("My Shop")).toBeVisible();
    await expect.poll(() => text(page), name).toContain(words);
    await expect(page.getByRole("button", { name: "Get the app" })).toBeHidden();
    expect(await moved(page), name).toEqual([]);
    await looksRight(page, `android-on-${name}`);
    expect(wrong, name).toEqual([]);
    await context.close();
  }
});

test("without an answer the page is whole, and goes on by itself", async ({ browser }) => {
  const link = await stage.link("My Demo", "org.example.wait");
  const { context, page, wrong } = await visitor(browser);
  const asked = () => stage.front.seen.filter((r) => r.startsWith("POST /v1/install-links/lookup")).length;

  stage.knowsMacs(false); // 503 trust_unknown, Retry-After: 5
  await page.goto(link.url);
  await expect(page.getByText("We cannot look at your link at the moment. This page tries again by itself.")).toBeVisible();
  const since = Date.now();
  const first = asked();
  expect(page.url()).toBe(link.url);
  expect(await moved(page)).toEqual([]);
  await looksRight(page, "busy");
  stage.knowsMacs(true);
  await expect.poll(asked).toBe(first + 1);
  expect(Date.now() - since, "it came back before the pause was over").toBeGreaterThan(4000);
  await expect(page.getByText("My Demo")).toBeVisible();

  for (const mood of ["cut", "nobody there"] as const) {
    stage.front.builds = mood;
    await page.reload();
    const news = page.getByRole("status").filter({ hasText: "We do not reach our service. Look at your connection: this page tries again by itself." });
    await expect(news).toBeVisible();
    if (mood === "cut") await looksRight(page, "no-net");
    stage.front.builds = "pass";
    await page.evaluate(() => window.dispatchEvent(new Event("online")));
    await expect(page.getByText("My Demo")).toBeVisible();
  }
  expect(wrong.filter((w) => !w.includes("CORS policy")), "the entry has no word for the page").toEqual([]);
  await context.close();
});

test("without the script it says what this is and what to do", async ({ browser }) => {
  const link = await stage.link("My Demo", "org.example.no-script");
  for (const [name, device] of [["phone", IPHONE], ["computer", COMPUTER]] as const) {
    const { context, page } = await visitor(browser, { ...device, javaScriptEnabled: false });
    await page.goto(link.url);
    const said = await text(page);
    for (const part of [
      "Your app is ready for your phone",
      "Without JavaScript this page cannot show the app, get it or copy the link. To open it here does not use it up.",
      "Keep this link: it is good for 24 hours after it was made.",
    ]) expect(said, name).toContain(part);
    expect(said, `${name}: nothing that needs the script`).not.toMatch(/camera|Copy the link|Get the app/);
    await keep(page, `no-script-${name}-light`);
    await context.close();
  }
});

test("a computer shows the link for the camera of the phone, another phone sends it on", async ({ browser }) => {
  const link = await stage.link("My Demo", "org.example.elsewhere");
  {
    const { context, page, wrong } = await visitor(browser, COMPUTER);
    stage.front.builds = "slow";
    await page.goto(link.url);
    await expect(page.getByText("My Demo")).toBeVisible();
    await expect(page.getByRole("img", { name: "QR code of this link" })).toBeVisible();
    const said = await text(page);
    expect(said).toContain("Open this link on your phone: point its camera at this code.");
    expect(said).toContain("Or copy the link, and send it to your phone.");
    expect(said).not.toMatch(/paste the link there|not an iPhone/);
    expect(await moved(page)).toEqual([]);
    await looksRight(page, "computer");
    await page.emulateMedia({ forcedColors: "active" });
    const stops: string[] = [];
    for (let i = 0; i < 5; i++) {
      await page.keyboard.press("Tab");
      stops.push(await focused(page));
    }
    expect(stops.join()).toMatch(/^ioGrid home: solid 2px,.* theme: solid 2px,Copy the link: solid 2px,Privacy: solid 2px,Terms: solid 2px$/);
    expect(wrong).toEqual([]);
    await context.close();
  }
  const { context, page, wrong } = await visitor(browser, ANDROID);
  await page.goto(link.url);
  await expect.poll(() => text(page)).toContain("This is not an iPhone. Open this link on your iPhone: copy it here, and send it there.");
  await expect(page.getByRole("img", { name: "QR code of this link" })).toBeHidden();
  await expect(page.getByText("My Demo")).toBeVisible();
  expect(await moved(page)).toEqual([]);
  await looksRight(page, "another-phone");
  expect(wrong).toEqual([]);
  await context.close();
});

test("a browser that does not let the page copy gets the link in a field", async ({ browser }) => {
  const link = await stage.link("My Demo", "org.example.copy");
  const { context, page, wrong } = await visitor(browser);
  await page.addInitScript(() => Object.defineProperty(navigator, "clipboard", { value: undefined }));
  await page.goto(`${link.url}).`); // as it can stand in a sentence
  await page.getByRole("button", { name: "Copy the link" }).click();
  const field = page.getByRole("textbox", { name: "The link" });
  await expect(field).toBeFocused();
  await expect(field).toHaveValue(link.url);
  await looksRight(page, "copy-by-hand");
  await page.emulateMedia({ forcedColors: "active" });
  expect(await focused(page)).toBe("The link: solid 2px");
  expect(wrong).toEqual([]);
  await context.close();
});

test("the preview of a messenger tells nothing, and everybody gets the same page", async () => {
  const get = async (address: string, headers: Record<string, string> = {}) => {
    const r = await fetch(stage.web.url + address, { redirect: "manual", headers });
    return { status: r.status, leadsTo: r.headers.get("location"), type: r.headers.get("content-type") ?? "", body: await r.text() };
  };
  for (const [address, title] of [["/install/b", "Your app is ready for your phone"], ["/install/i", "Somebody shares an app with you"]] as const) {
    const pages = await Promise.all([userAgent, "WhatsApp/2.24", "curl/8"].map((who) => get(address, { "user-agent": who })));
    for (const { status, body } of pages) {
      expect(status, address).toBe(200); // although the rest leads to the sign-in, and without a redirect
      expect(body).toContain(`<title>${title}</title>`);
      expect(body).toContain(`<meta property="og:title" content="${title}"/>`);
      expect(body).toContain('<meta name="robots" content="noindex, nofollow"/>');
      expect(body).not.toMatch(/canonical|og:url|og:image|\/_m\/|ld\+json|Demo/);
    }
    // Next.js puts the head of the page elsewhere for a program that fetches previews. What stands there is the same.
    const [one, ...others] = pages.map(({ body }) => ({
      main: /<main.*<\/main>/s.exec(body)![0],
      head: [...body.matchAll(/<(?:title|meta)[^>]*>/g)].map(String).sort(),
    }));
    for (const o of others) expect(o).toEqual(one);
  }
  expect((await get("/home")).leadsTo).toMatch(/\/in\?to=%2Fhome$/);

  // All else below /install/ is no page for a link, and the files of the installer stay what they are.
  for (const address of ["/install/x", "/install/b/x", "/install/B", "/install/b%23abc", "/install/macos"]) {
    const { status, body } = await get(address);
    expect(status, address).toBe(404);
    expect(body, address).toContain(NOT_WHOLE);
    expect(body, address).not.toMatch(/\/_m\/|ld\+json/);
  }
  for (const system of ["mac", "linux", "win"]) {
    const { status, body } = await get(`/install/${system}`);
    expect([status, body === readFileSync(path.join(__dirname, "../../public/install", system), "utf8")], system).toEqual([200, true]);
  }
  expect((await get("/install")).body).toContain("Install ioGrid");
  const apple = await get("/.well-known/apple-app-site-association");
  expect([apple.status, apple.type]).toEqual([200, "application/json"]);
  expect(apple.body).not.toContain("/install/");
});

test("once the app is out, the page says where it is, and iOS learns which one it is", async ({ browser }) => {
  const link = await stage.link("My Demo", "org.example.out");
  await stage.web.stop();
  await stage.web.start({ IOGRID_INSTALL_APP_URL: "https://store.example/app", IOGRID_INSTALL_APP_ID: "ABCDE12345.org.example.helper" });
  const { context, page, wrong } = await visitor(browser);
  await page.goto(link.url);
  await expect(page.getByText("My Demo")).toBeVisible();
  await expect(page.getByRole("link", { name: "Get the app" })).toHaveAttribute("href", "https://store.example/app");
  const said = await text(page);
  expect(said).toContain("Get the app Then go back to where you found this link and tap it once more: it is good until");
  expect(said).toContain("Do you have the app already? Copy the link, open the app that installs it, and paste the link there.");
  expect(await moved(page)).toEqual([]);
  await looksRight(page, "app-is-out");
  const { applinks } = (await (await fetch(`${stage.web.url}/.well-known/apple-app-site-association`)).json()) as { applinks: { details: unknown[] } };
  expect(applinks.details[1]).toEqual({ appIDs: ["ABCDE12345.org.example.helper"], components: [{ "/": "/install/b" }, { "/": "/install/i" }] });
  expect(wrong).toEqual([]);
  await context.close();
});
