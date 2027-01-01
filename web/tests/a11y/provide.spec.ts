import { test, expect, type Page } from "@playwright/test";
import AxeBuilder from "@axe-core/playwright";

import { asOwner } from "../owner";
import { onA, onAMac, signIn } from "../session";

/**
 * Accessibility — WCAG 2.2 AA scan of the publicly-reachable surfaces.
 *
 * Same pass/fail policy as account.spec.ts:
 *   - impact >= "serious" → fail
 *   - impact "minor"/"moderate" → log + follow-up issue
 *
 * Routes covered:
 *   - / (marketing homepage — already in account.spec but kept here
 *     for fan-out parallelism)
 *   - /install (the commands and the package links)
 *   - /vpn (consumer SOCKS5 landing — many CTAs)
 *   - /macs/new and the pages below it (the last one signed in, before and
 *     after the line is made; light and dark)
 *   - /connect (a Mac that joins without the Terminal, and a computer with
 *     Linux, step by step)
 *   - the pages of an owner of machines (signed in; light and dark, and
 *     on a mobile)
 *
 * /home and what is behind it requires an authenticated session — the middleware
 * short-circuits it to /account, so scanning it without one would just
 * rescan the sign-in panel.
 */

const SEVERE = new Set(["serious", "critical"]);

const DEV_OVERLAY_SELECTORS = [
  "nextjs-portal",
  "[data-nextjs-toast]",
  "[data-nextjs-dialog]",
  "[data-nextjs-dialog-overlay]",
  "[data-nextjs-call-stack-frame]",
  "[data-nextjs-scroll-focus-boundary]",
  "[data-has-source]",
];

async function scan(page: Page, label: string) {
  let builder = new AxeBuilder({ page }).withTags([
    "wcag2a",
    "wcag2aa",
    "wcag21a",
    "wcag21aa",
    "wcag22aa",
    "best-practice",
  ]);
  for (const sel of DEV_OVERLAY_SELECTORS) {
    builder = builder.exclude(sel);
  }
  const results = await builder.analyze();

  const severe = results.violations.filter((v) =>
    SEVERE.has(v.impact ?? "minor"),
  );
  if (severe.length > 0) {
    console.error(
      `[a11y:${label}] ${severe.length} serious/critical violations:`,
      severe.map((v) => ({
        id: v.id,
        impact: v.impact,
        help: v.help,
        helpUrl: v.helpUrl,
        nodes: v.nodes.map((n) => n.target),
      })),
    );
  }
  expect(severe, `Serious WCAG violations on ${label}`).toEqual([]);
}

const ROUTES: Array<{ path: string; label: string }> = [
  { path: "/", label: "home" },
  { path: "/install", label: "install" },
  { path: "/vpn", label: "vpn" },
  { path: "/vpn?on=linux", label: "vpn on linux" },
  { path: "/providers", label: "owners of a computer" },
  { path: "/soon/vpn", label: "vpn elsewhere" },
  // Always dark, also for whoever has chosen Day: the browser of this test asks for light.
  ...["/terms", "/privacy", "/legal/mobile-eula", "/legal/mobile-privacy", "/help", "/prices", "/today", "/phone"].map((path) => ({ path, label: path })),
];

for (const route of ROUTES) {
  test(`WCAG 2.2 AA — ${route.path}`, async ({ page }) => {
    await page.goto(route.path, { waitUntil: "domcontentloaded" });
    await scan(page, route.label);
  });
}

for (const colorScheme of ["light", "dark"] as const) {
  test(`WCAG 2.2 AA — /macs/new/get, ${colorScheme}`, async ({ page, context }) => {
    await page.emulateMedia({ colorScheme, reducedMotion: "reduce" });
    await signIn(context, {
      id: "00000000-0000-4000-8000-0000000000aa",
      email: "alice@example.com",
    });
    const machine = { id: "m1", name: "Test machine" };
    let answer: object = { state: "waiting" };
    await page.route("**/api/v1/provide/pairing-tokens/the-id", (r) =>
      r.fulfill({ json: answer }),
    );
    await page.route("**/api/v1/provide/pairing-tokens", (r) =>
      r.fulfill({
        status: 201,
        json: {
          id: "the-id",
          token: "0123456789abcdef0123456789abcdef",
          expires_at: "2026-01-01T10:29:00Z",
          expires_in: 1800,
        },
      }),
    );
    await page.goto("/macs/new/get?system=mac");
    await scan(page, `the page with the line, ${colorScheme}`);

    // By keyboard alone: choose the system, get the line, copy it.
    await page.getByText("Is it no Mac?").focus();
    await page.keyboard.press("Enter");
    await page.keyboard.press("Tab");
    await expect(page.getByRole("radio", { name: "macOS" })).toBeFocused();
    await page.keyboard.press("ArrowDown");
    await expect(page.getByRole("radio", { name: "Linux" })).toBeChecked();
    await scan(page, `another system, ${colorScheme}`);
    await page.getByRole("button", { name: "Get the line" }).focus();
    await page.keyboard.press("Enter");
    await expect(
      page.getByRole("heading", { name: /the line to paste/i }),
    ).toBeFocused();
    await page.keyboard.press("Tab");
    await expect(
      page.getByRole("button", { name: "Copy the line" }),
    ).toBeFocused();
    await scan(page, `the line, ${colorScheme}`);

    // The focus is on the button that goes away with the used command.
    answer = { state: "paired", machine };
    await expect(page.getByTestId("machine-status")).toContainText(
      "Test machine is in your account.",
      { timeout: 10_000 },
    );
    await expect(
      page.getByRole("heading", { name: "Your computer" }),
    ).toBeFocused();

    answer = { state: "online", machine };
    await expect(page.getByTestId("machine-status")).toHaveText(
      "Test machine is connected.",
      { timeout: 10_000 },
    );
    await scan(page, `the line, used, ${colorScheme}`);
  });
}

for (const colorScheme of ["light", "dark"] as const) {
  test(`WCAG 2.2 AA — /connect, ${colorScheme}`, async ({ page, context }) => {
    const mac = `v=1&s=${"0f".repeat(32)}&name=Mac+mini&apple=1&macos=26&memory=16&cpus=10&xcode=0&iphone=off&android=off&free=60`;
    await page.emulateMedia({ colorScheme, reducedMotion: "reduce" });
    await page.goto(`/connect#${mac}`);
    await expect(page.getByRole("heading", { name: "Open this on the Mac itself" })).toBeVisible();
    await scan(page, `connect on another device, ${colorScheme}`);
    await onAMac(context);
    await page.goto("/connect");
    await scan(page, `connect without a Mac, ${colorScheme}`);
    await page.goto(`/connect#${mac}`);
    await page.reload();
    await expect(page.getByRole("heading", { name: "Sign in to connect Mac mini" })).toBeVisible();
    await scan(page, `connect without a session, ${colorScheme}`);

    await signIn(context, { id: "00000000-0000-4000-8000-0000000000aa", email: "alice@example.com" });
    await page.route("**/api/v1/provide/pairing-tokens/the-id", (r) => r.fulfill({ json: { state: "waiting" } }));
    await page.route("**/api/v1/provide/pairing-tokens", (r) =>
      r.fulfill({ status: 201, json: { id: "the-id", token: "t", expires_at: "2026-01-01T10:29:00Z", expires_in: 1800 } }),
    );
    await page.goto("/connect");
    // By keyboard alone: switch it on, read what it means, connect.
    await page.getByRole("switch", { name: "Android phones and builds" }).focus();
    await page.keyboard.press("Space");
    await expect(page.getByRole("switch", { name: "Android phones and builds" })).toBeChecked();
    await expect(page.getByRole("heading", { name: "Before you say yes" })).toBeVisible();
    await scan(page, `connect, ${colorScheme}`);
    await context.route("http://127.0.0.1:7777/**", (r) => r.abort("connectionrefused"));
    await page.keyboard.press("Tab");
    await expect(page.getByRole("switch", { name: "iPhones and builds" })).toBeFocused();
    await page.keyboard.press("Tab");
    await expect(page.getByText("What they are, and how it is counted")).toBeFocused();
    await page.keyboard.press("Tab");
    await expect(page.getByRole("button", { name: "Connect it" })).toBeFocused();
    await page.keyboard.press("Enter");
    await expect.poll(() => page.url()).toMatch(/chrome-error/);

    await page.goto("/connect#connected");
    await page.reload();
    await expect(page.getByRole("heading", { name: "Mac mini is connected" })).toBeVisible();
    await scan(page, `connect, done, ${colorScheme}`);

    // One that runs Android phones alone, and one that can do nothing.
    await page.goto(`/connect#${mac.replace("memory=16", "memory=8")}&only=phones`);
    await page.reload();
    await page.getByRole("switch", { name: "Android phones" }).click();
    await page.getByText("What they are, and how it is counted").click();
    await scan(page, `connect, a small Mac, ${colorScheme}`);
    await page.goto(`/connect#${mac.replace("apple=1", "apple=0")}`);
    await page.reload();
    await expect(page.getByText("Not on this one")).toBeVisible();
    await scan(page, `connect, an Intel Mac, ${colorScheme}`);
  });
}

for (const colorScheme of ["light", "dark"] as const) {
  test(`WCAG 2.2 AA — /connect at a computer with Linux, ${colorScheme}`, async ({ page, context }) => {
    const computer = `v=1&s=${"0f".repeat(32)}&system=linux&name=laptop&memory=16&cpus=8&programs=on`;
    await page.emulateMedia({ colorScheme, reducedMotion: "reduce" });
    await onA(context, "Win32");
    await page.goto(`/connect#${computer}`);
    await expect(page.getByRole("heading", { name: "Open this on the computer itself" })).toBeVisible();
    await scan(page, `connect on another device, ${colorScheme}`);
    await page.goto("/connect?code");
    await scan(page, `the code without a session, ${colorScheme}`);

    await onA(context, "Linux x86_64");
    await signIn(context, { id: "00000000-0000-4000-8000-0000000000aa", email: "alice@example.com" });
    await page.route("**/api/v1/provide/pairing-tokens/the-id", (r) => r.fulfill({ json: { state: "waiting" } }));
    await page.route("**/api/v1/provide/pairing-tokens", (r) =>
      r.fulfill({ status: 201, json: { id: "the-id", token: `${"0f".repeat(16)}.YWzigKZAZXhhbXBsZS5jb20`, expires_at: "2026-01-01T10:29:00Z", expires_in: 1800 } }),
    );
    await page.goto(`/connect#${computer}`);
    await expect(page.getByRole("heading", { name: "Connect this computer?" })).toBeVisible();
    await scan(page, `connect, ${colorScheme}`);
    await context.route("http://127.0.0.1:7777/**", (r) => r.abort("connectionrefused"));
    await page.getByRole("button", { name: "Connect it" }).press("Enter");
    await expect.poll(() => page.url()).toMatch(/chrome-error/);
    await page.goto("/connect#connected");
    await expect(page.getByRole("heading", { name: "laptop is connected" })).toBeVisible();
    await scan(page, `connect, done, ${colorScheme}`);

    await page.goto("/connect?code");
    await page.getByRole("button", { name: "Show the code" }).press("Enter");
    await expect(page.getByRole("region", { name: "The code" })).toBeVisible();
    await scan(page, `the code, ${colorScheme}`);
  });
}

const OWNER_PAGES: [path: string, loaded: string][] = [
  ["/macs", "One of two computers earns."],
  ["/macs/11111111-0000-4000-8000-000000000000", "Others may use my internet line"],
  ["/macs/22222222-0000-4000-8000-000000000000", "What you can do"],
  ["/macs/new", "Which computer is it?"],
  ["/macs/new/mac", "Which Mac is it?"],
  ["/macs/new/gets", "Before you say yes"],
  ["/macs/new/small", "Welcome, small Mac."],
  ["/balance/earned", "Your own order, it earns nothing"],
  ["/macs/reports", "It was added to your account."],
  ["/you", "When we write to you"],
];
for (const [path, loaded] of OWNER_PAGES) {
  test(`WCAG 2.2 AA — ${path}`, async ({ page, context }) => {
    await asOwner(page, context);
    for (const colorScheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme, reducedMotion: "reduce" });
      await page.goto(path);
      await expect(page.getByText(loaded)).toBeVisible();
      await scan(page, `${path}, ${colorScheme}`);
    }
    await page.setViewportSize({ width: 390, height: 844 });
    await scan(page, `${path}, on a mobile`);
    // Nothing is wider than the screen.
    expect(
      await page.evaluate(() => document.documentElement.scrollWidth),
    ).toBeLessThanOrEqual(390);
  });
}

/** The question about a computer that may have been set up again: read, answered by the keyboard, and refused. */
test("WCAG 2.2 AA — is this the same computer?", async ({ page, context }, testInfo) => {
  const ago = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString();
  const [old, added] = [2, 1].map((n) => `${String(n).repeat(8)}-0000-4000-8000-000000000000`);
  const mac = {
    status: "PROVIDER_STATUS_ACTIVE",
    hostInfo: { platform: "PLATFORM_MACOS", architecture: "ARCHITECTURE_ARM64", osVersion: "macOS 26.5.1 Tahoe", daemonVersion: "0.1.13", totalMemoryMib: "24576", cpuModel: "Apple M4", cpuLogicalCores: 10 },
    capabilities: { supportedWorkloadTypes: ["WORKLOAD_TYPE_IOS_BUILD"], iosBuildEnabled: true },
  };
  const program = { version: "0.1.13", platform: "macos", state: "current", customers: 0, can: true, always: false, refused: false };
  await asOwner(page, context, undefined, {
    dashboard: {
      has_provider: true,
      providers: [
        { ...mac, id: { value: added }, displayName: "Studio Mac (2)", registeredAt: ago(30), lastSeenAt: ago(0) },
        { ...mac, id: { value: old }, displayName: "Studio Mac", registeredAt: ago(9000), lastSeenAt: ago(3000) },
      ],
      programs: { [added!]: { ...program, same_as: { id: old, name: "Studio Mac", seen_at: ago(3000) } }, [old!]: program },
    },
  });
  await page.route(`**/api/v1/provide/machines/${old}?same_as=${added}`, (r) => r.fulfill({ status: 409, json: { code: "still_at_work", message: "" } }));
  const card = page.getByTestId("same-computer");
  for (const path of ["/macs", `/macs/${added}`]) {
    for (const colorScheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme, reducedMotion: "reduce" });
      for (const [width, height] of [[1280, 900], [390, 844]] as const) {
        await page.setViewportSize({ width, height });
        await page.goto(path);
        await expect(card).toContainText("Is this the same computer?");
        await scan(page, `the question on ${path}, ${colorScheme}, ${width}`);
        expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
        await card.scrollIntoViewIfNeeded();
        await page.screenshot({ path: testInfo.outputPath(`${path === "/macs" ? "list" : "one"}-${colorScheme}-${width}.png`) });
      }
    }
  }
  await card.getByRole("button", { name: "Yes, it is the same" }).focus();
  await page.keyboard.press("Tab");
  await expect(card.getByRole("button", { name: "No, it is another one" })).toBeFocused();
  await page.keyboard.press("Shift+Tab");
  await page.keyboard.press("Enter");
  await expect(card.getByRole("alert")).toContainText("so they are two computers. Nothing was changed.");
  await scan(page, "the question, refused, dark, 390");
});

/** What he reads when the program from before still speaks: he may have two computers with one disk. */
test("WCAG 2.2 AA — do you have two of them?", async ({ page, context }, testInfo) => {
  const ago = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString();
  const id = `${"1".repeat(8)}-0000-4000-8000-000000000000`;
  await asOwner(page, context, undefined, {
    dashboard: {
      has_provider: true,
      providers: [
        {
          id: { value: id }, displayName: "Studio Mac", status: "PROVIDER_STATUS_ACTIVE", registeredAt: ago(9000), lastSeenAt: ago(0),
          hostInfo: { platform: "PLATFORM_MACOS", architecture: "ARCHITECTURE_ARM64", osVersion: "macOS 26.5.1 Tahoe", daemonVersion: "0.1.13", totalMemoryMib: "24576", cpuModel: "Apple M4", cpuLogicalCores: 10 },
          capabilities: { supportedWorkloadTypes: ["WORKLOAD_TYPE_IOS_BUILD"], iosBuildEnabled: true },
        },
      ],
      programs: { [id]: { version: "0.1.13", platform: "macos", state: "current", customers: 0, can: true, always: false, refused: false, old_key_seen_at: ago(4) } },
    },
  });
  const card = page.getByTestId("second-computer");
  for (const path of ["/macs", `/macs/${id}`]) {
    for (const colorScheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme, reducedMotion: "reduce" });
      for (const [width, height] of [[1280, 900], [390, 844]] as const) {
        await page.setViewportSize({ width, height });
        await page.goto(path);
        await expect(card).toContainText("Do you have two of them?");
        await scan(page, `the second computer on ${path}, ${colorScheme}, ${width}`);
        expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
        await card.scrollIntoViewIfNeeded();
        await page.screenshot({ path: testInfo.outputPath(`second-${path === "/macs" ? "list" : "one"}-${colorScheme}-${width}.png`) });
      }
    }
  }
  await expect(card.getByRole("link", { name: "Get a new command" })).toHaveAttribute("href", "/macs/new");
});

/** How an owner connects his Ping wallet, step by step, on his phone and in both colour schemes. */
test("WCAG 2.2 AA — a Ping wallet on /balance/earned", async ({ browser, baseURL }) => {
  const context = await browser.newContext({
    baseURL,
    viewport: { width: 390, height: 844 },
    userAgent: "Mozilla/5.0 (iPhone; CPU iPhone OS 26_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.1 Mobile/15E148 Safari/604.1",
  });
  const page = await context.newPage();
  await asOwner(page, context);
  const link = `cash://connect?to=iogrid&ask=${"a".repeat(32)}`;
  const wallet = { id: 7, address: "US517G5965aydkZ46HS38QLi7UQiSojurfbQfKCELFx", set_at: new Date(), usable_at: new Date(), usable: true, ping: true };
  let mine: object = { network: "devnet", wallet: null, connects_ping: true };
  let state: object = { id: "a-1", state: "waiting", link, good_until: new Date(Date.now() + 600_000) };
  // This stands before the answers of asOwner.
  await page.route("**/api/v1/provide/earnings/wallet**", (route) => {
    const at = new URL(route.request().url()).pathname;
    if (at.endsWith("/connect/a-1") && route.request().method() === "POST") mine = { ...mine, wallet };
    else if (at.includes("/connect")) return route.fulfill({ json: state });
    return route.fulfill({ json: mine });
  });
  await page.goto("/balance/earned");
  const card = page.locator("#wallet");
  const look = async (label: string) => {
    for (const colorScheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme, reducedMotion: "reduce" });
      await expect(page.locator("html.dark")).toHaveCount(colorScheme === "dark" ? 1 : 0);
      // A button fades from one scheme to the other. Halfway its colours are nobody's.
      await page.evaluate(() =>
        Promise.allSettled(document.getAnimations().filter((a) => a instanceof CSSTransition).map((a) => a.finished)),
      );
      await scan(page, `Ping wallet, ${label}, ${colorScheme}`);
    }
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  };

  await card.getByRole("button", { name: "Connect my Ping wallet" }).focus();
  await look("the choice");
  await page.keyboard.press("Enter");
  await expect(card.getByRole("heading", { name: "Connect your Ping wallet" })).toBeFocused();
  await expect(card.getByRole("link", { name: "Open Ping" })).toHaveAttribute("href", link);
  await look("waiting");

  state = { id: "a-1", state: "too_old" };
  await expect(card.getByRole("heading", { name: "This code is no longer good." })).toBeFocused();
  await look("too old");

  // A button that has just come is shut for a moment, against a second press, and Tab goes past one that is shut.
  await expect(card.getByRole("button", { name: "Get a new one" })).toBeEnabled();
  state = { id: "a-1", state: "proven", starts_with: "US51", ends_in: "ELFx" };
  await page.keyboard.press("Tab");
  await page.keyboard.press("Enter");
  await expect(card.getByRole("heading", { name: "Connect the wallet that starts with US51 and ends in ELFx?" })).toBeFocused();
  await look("the question");
  await expect(card.getByRole("button", { name: "Yes" })).toBeEnabled();
  await page.keyboard.press("Tab");
  await expect(card.getByRole("button", { name: "Yes" })).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(card.getByText("The wallet that ends in ELFx is connected.")).toBeFocused();
  await expect(card.getByRole("button", { name: /^Disconnect/ })).toBeVisible();
  await look("connected");
  await context.close();
});

test("WCAG 2.2 AA — one Mac, the questions before something ends", async ({ page, context }) => {
  await asOwner(page, context);
  for (const [colorScheme, width] of [["light", 1280], ["dark", 1280], ["light", 390], ["dark", 390]] as const) {
    await page.emulateMedia({ colorScheme, reducedMotion: "reduce" });
    await page.setViewportSize({ width, height: 844 });
    await page.goto("/macs/11111111-0000-4000-8000-000000000000");
    // By keyboard alone, and back.
    for (const [button, question, no] of [
      ["iPhones and builds", "Switch off iPhones and builds on Mac with M4?", "Keep it on"],
      ["Take it out Mac with M4", "Take Mac with M4 out of ioGrid?", "Keep it"],
    ] as const) {
      const opener = page.getByRole(no === "Keep it" ? "button" : "switch", { name: button });
      if (no === "Keep it on") {
        await page.getByText("Never do a kind of work").focus();
        await page.keyboard.press("Enter");
      }
      await opener.focus();
      await page.keyboard.press("Enter");
      await expect(page.getByRole("dialog", { name: question })).toBeVisible();
      await expect(page.getByRole("button", { name: no, exact: true })).toBeFocused();
      await scan(page, `${question} ${colorScheme}, ${width}`);
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
      const back = page.getByRole("button", { name: no, exact: true });
      await expect(back).toBeEnabled(); // an answer takes a press when it has stood there for a moment
      await back.press("Enter");
      await expect(opener).toBeFocused();
    }
  }
});

for (const [path, problem] of [
  ["/macs", "Your computers do not answer right now."],
  ["/balance/earned", "What your computers earned does not answer right now."],
] as const) {
  test(`WCAG 2.2 AA — ${path}, when the server gives no answer`, async ({ page, context }) => {
    await asOwner(page, context);
    await page.route("**/api/v1/**", (route) => route.fulfill({ status: 502, json: {} }));
    for (const colorScheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme, reducedMotion: "reduce" });
      await page.goto(path);
      await expect(page.getByText(problem)).toBeVisible();
      await scan(page, `${path} without an answer, ${colorScheme}`);
    }
  });
}

test("keyboard nav — every public shell route exposes a <main> landmark", async ({
  page,
}) => {
  for (const route of ["/", "/vpn", "/vpn?on=linux", "/providers", "/install", "/in", "/ask", "/soon/vpn"]) {
    await page.goto(route, { waitUntil: "domcontentloaded" });
    await page
      .locator("main")
      .first()
      .waitFor({ state: "attached", timeout: 10_000 });
    const mainCount = await page.locator("main").count();
    expect(
      mainCount,
      `${route} must expose at least one <main> landmark`,
    ).toBeGreaterThan(0);
  }
});
