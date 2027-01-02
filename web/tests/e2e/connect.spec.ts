import { randomUUID } from "node:crypto";
import { readFileSync } from "node:fs";
import path from "node:path";
import { expect, type Page, test } from "@playwright/test";

import { Machine, PROVIDERS } from "../machine";
import { onA, onAMac, signIn } from "../session";

/**
 * E2E — a Mac joins without the Terminal (docs/adr/0011-a-mac-joins-without-the-terminal.md).
 * The website and its services are real (with-backend.sh). The Mac is a stand-in: the page
 * that the program has on 127.0.0.1:7777 is its real one, from the folder of the program, and
 * this test does what the program does with the order (daemon/crates/core/src/connect.rs).
 */
const SECRET = "0123456789abcdef".repeat(4);
const FACTS = `v=1&s=${SECRET}&name=Mac+mini&apple=1&macos=26&memory=16&cpus=10&xcode=0&iphone=off&android=off&free=212`;
const page_of = (kind: string) =>
  readFileSync(path.resolve(__dirname, "../../../daemon/crates/ui-bridge/src/door", `connect.${kind}`), "utf8");

test.beforeEach(({ context }) => onAMac(context));

interface Order {
  secret: string;
  token: string;
  iphone?: boolean;
  android?: boolean;
  share?: boolean;
  mbits?: number;
  gb?: number;
  agreed?: boolean;
}

/** The Mac: `answer` decides about an order. */
async function aMac(page: Page, answer: (order: Order) => Promise<{ ok: boolean; words: string; next?: string; asks?: string[] }>) {
  await page.context().route("http://127.0.0.1:7777/**", async (route) => {
    const request = route.request();
    const { pathname } = new URL(request.url());
    if (request.method() === "POST") {
      const done = await answer(request.postDataJSON() as Order);
      return route.fulfill({ status: done.ok || done.asks ? 200 : 409, json: done });
    }
    if (pathname === "/connect.js") return route.fulfill({ contentType: "text/javascript", body: page_of("js") });
    if (pathname === "/connect.css") return route.fulfill({ contentType: "text/css", body: page_of("css") });
    return route.fulfill({ contentType: "text/html", body: page_of("html") });
  });
}

test("a person connects his Mac by its installer, signing in on the way", async ({ page, context, baseURL }, info) => {
  test.skip(!PROVIDERS, "needs the services of with-backend.sh");
  const asked: string[] = [];
  page.on("request", (r) => asked.push(`${r.url()} ${r.postData() ?? ""}`));
  const machine = new Machine(page.request, "Mac mini", info.outputPath("machine.key"));
  const orders: Order[] = [];
  await aMac(page, async (order) => {
    orders.push(order);
    expect(await machine.pair(order.token)).toBe(200);
    return { ok: true, words: "", next: `${baseURL}/connect#connected` };
  });

  await page.goto(`/connect#${FACTS}`);
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("Sign in to connect Mac mini");
  expect(page.url()).toBe(`${baseURL}/connect`);
  await page.getByRole("link", { name: "Sign in" }).click();
  await expect(page).toHaveURL(/\/in\?to=%2Fconnect$/);
  await signIn(context, { id: randomUUID(), email: "alice@example.com" });
  await page.goto(new URL(page.url()).searchParams.get("to")!);

  await expect(page.getByRole("heading", { level: 1 })).toHaveText("Connect this Mac?");
  await expect(page.getByText("to the account alice@example.com")).toBeVisible();
  await page.getByRole("switch", { name: "Android phones and builds" }).click();
  await expect(page.getByRole("region", { name: "Before you say yes" })).toBeVisible();
  await page.getByRole("button", { name: /^Connect it/ }).click();

  await expect(page.getByRole("heading", { level: 1 })).toHaveText("Mac mini is connected", { timeout: 10_000 });
  await expect(page.getByText("It is in your account alice@example.com.")).toBeVisible();
  expect(orders).toEqual([{ secret: SECRET, token: expect.any(String), iphone: false, android: true }]);
  await machine.reportIn();
  await expect(page.getByTestId("machine-status")).toHaveText("Mac mini has given its first sign.", { timeout: 15_000 });
  await expect(page.getByText("gets ready by itself")).toBeVisible();

  // The secret and the token have gone to the Mac alone.
  const { token } = orders[0]!;
  const elsewhere = asked.filter((r) => (r.includes(SECRET) || r.includes(token)) && !r.startsWith("http://127.0.0.1:7777/"));
  expect(elsewhere).toEqual([]);
  // And nobody finds them by going back.
  expect(await page.evaluate(() => JSON.stringify(localStorage))).not.toContain(SECRET);

  await page.getByRole("link", { name: "See what it does" }).click();
  await expect(page).toHaveURL(new RegExp(`/macs/${machine.id}$`));
  await expect(page.getByRole("heading", { level: 1 })).toContainText("Mac mini");
});

test("the Mac says no, and the person tries again", async ({ page, context, baseURL }, info) => {
  test.skip(!PROVIDERS, "needs the services of with-backend.sh");
  await signIn(context, { id: randomUUID(), email: "alice@example.com" });
  const machine = new Machine(page.request, "Mac mini", info.outputPath("machine.key"));
  const second = SECRET.split("").reverse().join("");
  await aMac(page, async (order) => {
    if (order.secret !== second) {
      return { ok: false, words: "ioGrid did not answer.", next: `${baseURL}/connect#${FACTS.replace(SECRET, second)}` };
    }
    expect(await machine.pair(order.token)).toBe(200);
    return { ok: true, words: "", next: `${baseURL}/connect#connected` };
  });
  await page.goto(`/connect#${FACTS}`);
  await page.getByRole("button", { name: /^Connect it/ }).click();
  await expect(page.getByRole("heading", { name: "It did not work" })).toBeVisible();
  await expect(page.getByText("ioGrid did not answer.")).toBeVisible();
  await page.getByRole("link", { name: "Try again" }).click();
  await page.getByRole("button", { name: /^Connect it/ }).click();
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("Mac mini is connected", { timeout: 10_000 });
});

test("the Mac goes only to the account that the page has shown", async ({ page, context }) => {
  test.skip(!PROVIDERS, "needs the services of with-backend.sh");
  const orders: Order[] = [];
  await aMac(page, async (order) => {
    orders.push(order);
    return { ok: false, words: "", next: "" };
  });
  await signIn(context, { id: randomUUID(), email: "alice@example.com" });
  await page.goto(`/connect#${FACTS}`);
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("Connect this Mac?");
  await expect(page.getByText("to the account alice@example.com")).toBeVisible();
  // In another tab.
  await signIn(context, { id: randomUUID(), email: "bob@example.com" });
  await page.getByRole("button", { name: /^Connect it/ }).click();
  await expect(page.getByRole("alert").filter({ hasText: "Nothing was connected" })).toContainText("You are signed in as bob@example.com now");
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("Connect this Mac?");
  await expect(page.getByText("to the account bob@example.com")).toBeVisible();
  expect(orders).toEqual([]);
});

// Whoever writes the address, the program does nothing before that click (docs/adr/0033, decision 2).
test("sharing the internet begins with a click on the Mac's own page", async ({ page, baseURL }) => {
  const means = ["People whom you do not know go into the internet through this computer.", "They get at most 50 Mbit/s and 300 GB in a month."];
  const orders: Order[] = [];
  await aMac(page, async (order) => {
    orders.push(order);
    if (order.share && !order.agreed) return { ok: false, words: "It begins only when you say yes here.", asks: means };
    return { ok: true, words: "", next: `${baseURL}/connect#connected` };
  });
  await page.clock.install();
  const rest = { secret: SECRET, token: "", iphone: false, android: true };
  const all = { ...rest, share: true, mbits: 50, gb: 300 };
  for (const [hours, answer, sends] of [
    [1, "Yes, share my internet", { ...all, agreed: true }],
    [2, "No, leave it as it is", rest],
  ] as const) {
    orders.length = 0;
    await page.clock.pauseAt(Date.now() + hours * 3_600_000);
    await page.goto(`http://127.0.0.1:7777/connect#s=${SECRET}&token=&iphone=off&android=on&share=on&mbits=50&gb=300&agreed=true`);
    await expect(page.getByRole("heading", { level: 1 })).toHaveText("Share my internet?");
    await expect(page.getByText("It begins only when you say yes here.")).toBeVisible();
    await expect(page.getByRole("listitem")).toHaveText(means);
    expect(orders).toEqual([all]);
    // Somebody who clicks where the button of the page before was has said nothing.
    const button = page.getByRole("button", { name: answer });
    await expect(button).toBeDisabled();
    await page.clock.runFor(1000);
    await button.click();
    await page.waitForURL((url) => url.origin === new URL(baseURL!).origin);
    expect(orders).toEqual([all, sends]);
  }
});

test("a browser that does not reach the Mac finds the way", async ({ page, context }) => {
  test.skip(!PROVIDERS, "needs the services of with-backend.sh");
  await signIn(context, { id: randomUUID(), email: "alice@example.com" });
  await context.route("http://127.0.0.1:7777/**", (route) => route.abort("connectionrefused"));
  await page.goto(`/connect#${FACTS}`);
  await page.getByRole("button", { name: /^Connect it/ }).click();
  await expect.poll(() => page.url()).toMatch(/chrome-error/);
  await page.goBack();
  await expect(page.getByText("If this browser did not reach the Mac")).toBeVisible();
  await page.getByRole("link", { name: "the line for the Terminal" }).click();
  await expect(page).toHaveURL(/\/macs\/new\/get\?system=mac#command$/);
  await expect(page.getByRole("button", { name: "Get the line" })).toBeVisible();
});

test("the page fits a small screen", async ({ page, context }) => {
  await signIn(context, { id: randomUUID(), email: `${"long".repeat(12)}@example.com` });
  await page.setViewportSize({ width: 360, height: 740 });
  await page.goto(`/connect#${FACTS.replace("Mac+mini", "a-long-host-name.".repeat(4))}`);
  await page.getByRole("switch", { name: "iPhones and builds" }).click();
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
  expect(overflow, "the page is wider than the screen").toBeLessThanOrEqual(0);
});

test("a person connects his computer with Linux from the application on it", async ({ page, context, baseURL }, info) => {
  test.skip(!PROVIDERS, "needs the services of with-backend.sh");
  await onA(context, "Linux x86_64");
  await signIn(context, { id: randomUUID(), email: "bob@example.com" });
  const machine = new Machine(page.request, "laptop", info.outputPath("machine.key"));
  const orders: Order[] = [];
  await aMac(page, async (order) => {
    orders.push(order);
    expect(await machine.pair(order.token)).toBe(200);
    return { ok: true, words: "", next: `${baseURL}/connect#connected` };
  });

  await page.goto(`/connect#v=1&s=${SECRET}&system=linux&name=laptop&memory=16&cpus=8&programs=on`);
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("Connect this computer?");
  await expect(page.getByText("to the account bob@example.com")).toBeVisible();
  await page.getByRole("button", { name: "Connect it" }).click();
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("laptop is connected", { timeout: 10_000 });
  // Nothing of a Mac: the program would refuse the whole order.
  expect(orders).toEqual([{ secret: SECRET, token: expect.any(String) }]);
  await machine.reportIn();
  await expect(page.getByTestId("machine-status")).toHaveText("laptop has given its first sign.", { timeout: 15_000 });
});

test("a code connects a computer without a browser", async ({ page, context }, info) => {
  test.skip(!PROVIDERS, "needs the services of with-backend.sh");
  await page.goto("/connect?code");
  await page.getByRole("link", { name: "Sign in" }).click();
  await page.waitForURL("**/in?to=*");
  await signIn(context, { id: randomUUID(), email: "carol@example.com" });
  await page.goto(new URL(page.url()).searchParams.get("to")!);
  await page.getByRole("button", { name: "Show the code" }).click();
  const code = (await page.getByTestId("install-command").textContent())!;
  const machine = new Machine(page.request, "server", info.outputPath("machine.key"));
  expect(await machine.pair(code)).toBe(200);
  await expect(page.getByTestId("machine-status")).toHaveText("server is in your account now. Go on at the computer.", { timeout: 15_000 });
  // It counts once.
  expect(await new Machine(page.request, "another", info.outputPath("another.key")).pair(code)).not.toBe(200);
});
