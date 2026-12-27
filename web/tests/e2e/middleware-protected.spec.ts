import { test, expect } from "@playwright/test";

/**
 * E2E — middleware gate on the pages of somebody who is signed in.
 *
 * Regression test for #204: previously, `src/middleware.ts` imported
 * `@/lib/auth`, which transitively pulled `nodemailer`. The edge runtime
 * does not support `stream` / `setImmediate`, so module-eval threw
 *   `TypeError: Cannot redefine property: __import_unsupported`
 * The middleware silently failed and the protected route rendered
 * instead of redirecting an unauthenticated visitor to the sign-in.
 *
 * After the split-auth fix (`@/auth.config` is edge-safe, `@/lib/auth`
 * is node-only), the middleware boots cleanly in the edge runtime and
 * the unauthenticated visitor lands on /in with a `to`
 * preserving their original destination.
 *
 * We assert the strong contract: the response must NOT be a 5xx, and
 * the URL must end on /in?to=<original>. We do NOT assert
 * a specific 302 vs 307 — Next.js may use either for middleware
 * redirects depending on the request method.
 *
 * /admin is NOT in this list anymore — admin routes moved to the
 * independent admin/ app on admin.iogrid.org in EPIC #422 Phase 1,
 * so /admin on web/ now 404s (not redirects). The admin app gets its
 * own equivalent middleware-protected e2e in a follow-up.
 */
test.describe("middleware — protected route gate (no edge crash)", () => {
  for (const target of ["/home", "/macs/new/get", "/balance"]) {
    test(`unauthenticated GET ${target} leads to /in`, async ({
      page,
    }) => {
      const response = await page.goto(target, {
        waitUntil: "domcontentloaded",
      });

      // Hard contract: no 5xx. If the edge runtime crashes we get a 500
      // here and the regression is back.
      expect(
        response?.status(),
        `GET ${target} must not 5xx (edge runtime crash)`,
      ).toBeLessThan(500);

      // The middleware sends us to /in with a `to` that
      // preserves the original destination so the user lands back where
      // they intended after signing in.
      await expect(page).toHaveURL(/\/in\?to=/);
      const url = new URL(page.url());
      expect(url.searchParams.get("to")).toBe(target);

      // The sign-in surface must render (not a blank page from a half-
      // crashed middleware).
      await expect(
        page.getByRole("heading", { name: "Sign in" }),
      ).toBeVisible();
    });
  }

  test("everybody may read what it takes to share a Mac, and what it brings", async ({ page }) => {
    for (const [target, title] of [["/macs/new", "Which computer is it?"], ["/macs/new/gets", "What it would bring"], ["/macs/new/small", "Welcome, small Mac."], ["/macs/new/pc", "Welcome, Windows PC."]] as const) {
      await page.goto(target);
      await expect(page).toHaveURL(new RegExp(`${target}$`));
      await expect(page.getByRole("heading", { level: 1 })).toHaveText(title);
      await expect(page.getByRole("link", { name: "Sign in", exact: true })).toBeVisible();
    }
  });

  test("the way back keeps what the address asks for", async ({ page }) => {
    const target = "/balance?workspace=x";
    await page.goto(target, { waitUntil: "domcontentloaded" });
    const url = new URL(page.url());
    expect(url.pathname).toBe("/in");
    expect([...url.searchParams]).toEqual([["to", target]]);
  });
});
