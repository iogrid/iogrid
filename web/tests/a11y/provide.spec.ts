import { test, expect, type Page } from "@playwright/test";
import AxeBuilder from "@axe-core/playwright";

import { asOwner } from "../owner";
import { signIn } from "../session";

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
 *   - /onboard (signed in; before and after the command is made, light
 *     and dark)
 *   - the pages of an owner of machines (signed in; light and dark, and
 *     on a mobile)
 *
 * /customer/* requires an authenticated session — the middleware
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
];

for (const route of ROUTES) {
  test(`WCAG 2.2 AA — ${route.path}`, async ({ page }) => {
    await page.goto(route.path, { waitUntil: "domcontentloaded" });
    await scan(page, route.label);
  });
}

for (const colorScheme of ["light", "dark"] as const) {
  test(`WCAG 2.2 AA — /onboard, ${colorScheme}`, async ({ page, context }) => {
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
    await page.goto("/onboard");
    await scan(page, `onboard, ${colorScheme}`);

    // By keyboard alone: choose the system, get the command, copy it.
    await page.getByRole("radio", { name: "macOS" }).focus();
    await page.keyboard.press("ArrowDown");
    await expect(page.getByRole("radio", { name: "Linux" })).toBeChecked();
    await page.keyboard.press("Tab");
    await expect(page.getByRole("link", { name: "terms for owners" })).toBeFocused();
    await page.keyboard.press("Tab");
    await page.keyboard.press("Enter");
    await expect(
      page.getByRole("heading", { name: /run this command/i }),
    ).toBeFocused();
    await page.keyboard.press("Tab");
    await expect(
      page.getByRole("button", { name: "Copy the command" }),
    ).toBeFocused();
    await scan(page, `onboard with the command, ${colorScheme}`);

    // The focus is on the button that goes away with the used command.
    answer = { state: "paired", machine };
    await expect(page.getByTestId("machine-status")).toContainText(
      "Test machine is connected to your account.",
      { timeout: 10_000 },
    );
    await expect(
      page.getByRole("heading", { name: "Your machine" }),
    ).toBeFocused();

    answer = { state: "online", machine };
    await expect(page.getByTestId("machine-status")).toHaveText(
      "Test machine is online.",
      { timeout: 10_000 },
    );
    await scan(page, `onboard with the machine, ${colorScheme}`);
  });
}

const OWNER_PAGES: [path: string, loaded: string][] = [
  ["/provider", "Mac with M4"],
  ["/provider/earnings", "Your own order, earns nothing"],
  ["/provider/audit", "It was added to your account."],
  ["/account/wallets", "Unbind"],
  ["/account/notifications", "You get no mail"],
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

test("WCAG 2.2 AA — /provider, the question before a machine is removed", async ({ page, context }) => {
  await asOwner(page, context);
  for (const [colorScheme, width] of [["light", 1280], ["dark", 1280], ["light", 390], ["dark", 390]] as const) {
    await page.emulateMedia({ colorScheme, reducedMotion: "reduce" });
    await page.setViewportSize({ width, height: 844 });
    await page.goto("/provider");
    // By keyboard alone, and back.
    const opener = page.getByRole("button", { name: "Remove this machine: Mac with M4" });
    await opener.focus();
    await page.keyboard.press("Enter");
    await expect(page.getByRole("heading", { name: "Remove Mac with M4 from your account?" })).toBeFocused();
    await scan(page, `the question, ${colorScheme}, ${width}`);
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
    await page.getByRole("button", { name: "Keep it" }).press("Enter");
    await expect(opener).toBeFocused();
  }
});

for (const [path, problem] of [
  ["/provider", "This page could not be loaded"],
  ["/account/wallets", "Couldn't load wallets"],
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
  for (const route of ["/", "/install", "/account", "/vpn"]) {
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
