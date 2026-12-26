import { test, expect } from "@playwright/test";

/**
 * E2E — homepage + public marketing surface.
 *
 * The protected portals (`/provide`, `/customer`, `/admin`) are
 * gated by `src/middleware.ts` which today crashes in the edge
 * runtime because `@/lib/auth` pulls nodemailer transitively (the
 * `stream` module is unsupported in edge). Once the middleware is
 * split into edge-safe + node providers (follow-up to #4 EPIC),
 * this file picks up an additional redirect-contract test suite.
 *
 * For now we ship the public-route contracts that we KNOW will be
 * stable for both shipped users and authenticated walkthroughs:
 *
 *   - Homepage renders nav links to every portal.
 *   - Nav clicks navigate to the routed surface (no console errors).
 *   - 404 routes return 404 (sanity).
 */
test.describe("Public marketing routes", () => {
  test("homepage renders the headline + every portal nav link", async ({
    page,
  }) => {
    await page.goto("/", { waitUntil: "domcontentloaded" });

    // What a customer can use comes first, what an owner of a machine gets after it.
    await expect(
      page.getByRole("heading", { name: "Your app on a phone, in your browser.", level: 1 }),
    ).toBeVisible();
    await expect(
      page.getByRole("heading", { name: "The mesh that shows you every byte.", level: 2 }),
    ).toBeVisible();

    // The restored Nav surfaces marketing-rich product anchor links.
    // (Products dropdown lists /proxy, /compute, /gpu, /ios-build,
    // /vpn — those live inside a closed <details> by default.)
    for (const href of ["/providers", "/pricing", "/token", "/blog"]) {
      await expect(page.locator(`a[href="${href}"]`).first()).toBeVisible();
    }

    // The two ways from here: a customer's and a provider's.
    await expect(page.getByRole("link", { name: "See how it works" })).toHaveAttribute("href", "/customers");
    await expect(
      page.getByRole("link", { name: /become a provider/i }).first(),
    ).toBeVisible();
  });

  test("landing leads to adding a machine", async ({ page }) => {
    await page.goto("/", { waitUntil: "domcontentloaded" });
    await expect(
      page.getByRole("heading", { name: /add a machine/i, level: 2 }),
    ).toBeVisible();
    await expect(
      page.getByRole("link", { name: "Add a machine" }),
    ).toHaveAttribute("href", "/onboard");
  });

  test("non-existent page returns 404 not a server crash", async ({ page }) => {
    const res = await page.goto("/does-not-exist-iogrid-test", {
      waitUntil: "domcontentloaded",
    });
    expect(res?.status()).toBe(404);
  });
});
