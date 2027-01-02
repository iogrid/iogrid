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
 *   - The public page says what ioGrid is and leads to both sides.
 *   - 404 routes return 404 (sanity).
 */
test.describe("Public marketing routes", () => {
  test("the public page: what to share, what to use, and the way to each", async ({ page }) => {
    await page.goto("/", { waitUntil: "domcontentloaded" });
    await expect(page.getByRole("heading", { name: "Everyone’s computers, one network.", level: 1 })).toBeVisible();
    for (const name of ["What you can use.", "Your computer can earn.", "Your computer stays yours."]) {
      await expect(page.getByRole("heading", { name, level: 2, exact: true })).toBeVisible();
    }
    for (const name of ["Go online from another country.", "An Android in your browser, an iPhone later.", "Your code becomes a finished app.", "Answers, pictures and speech.", "A home for your website or bot."]) {
      await expect(page.getByRole("heading", { name, level: 3, exact: true })).toBeVisible();
    }
    for (const href of ["/vpn", "/providers", "/prices", "/today", "/help", "/soon/gpu"]) {
      await expect(page.locator(`a[href="${href}"]`).first()).toBeVisible();
    }
    // Open to everybody here: the phones are behind the door, and what a Mac would bring everybody may read.
    await expect(page.getByRole("link", { name: "Open a phone" }).first()).toHaveAttribute("href", /^\/in\?to=/);
    await expect(page.getByRole("region", { name: "Share your computer" }).getByRole("link", { name: "Share a computer" })).toHaveAttribute("href", "/macs/new");
  });

  test("from there to the phones without signing in, where one opens by itself", async ({ page }) => {
    await page.goto("/");
    await page.getByRole("link", { name: /^See one open/ }).first().click();
    await expect(page).toHaveURL(/\/phone#open$/);
    await expect(page.getByRole("heading", { name: "A phone in your browser.", level: 1 })).toBeVisible();
    await expect(page.getByText(/^(?:An Android opens|It is open)\. Shown ten times faster/)).toBeAttached();
    await expect(page.getByRole("heading", { name: "Your Mac earns while it rests.", level: 2 })).toBeVisible();
  });

  test("non-existent page returns 404 not a server crash", async ({ page }) => {
    const res = await page.goto("/does-not-exist-iogrid-test", {
      waitUntil: "domcontentloaded",
    });
    expect(res?.status()).toBe(404);
  });
});
