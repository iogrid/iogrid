import { test, expect } from "@playwright/test";

/**
 * E2E — /install page + the proxy.iogrid.org BFF contract.
 *
 * The actual SOCKS5 fetch test lives in the daemon test suite
 * (daemon/tests/socks5_proxy_test.rs); it needs a live VPN entry and
 * cannot run from inside a Playwright browser. What we *can* verify
 * from the web plane is:
 *
 *   1. /install explains the command for every system and leads to the page
 *      where a signed-in person gets it (/onboard).
 *   2. /install links the packages of a release, and only those that exist.
 *   3. /vpn (the consumer-VPN landing) is reachable from the homepage
 *      nav — the SOCKS5 entry point is documented there.
 *
 * If any of the platform CTAs go missing the proxy-fetch onboarding
 * flow breaks for end users; this spec is the canary.
 */
test.describe("/install + proxy onboarding surface", () => {
  test("install page lists Mac / Win / Linux platform sections", async ({
    page,
  }) => {
    await page.goto("/install", { waitUntil: "domcontentloaded" });

    await expect(
      page.getByRole("heading", { name: /install iogrid/i, level: 1 }),
    ).toBeVisible();

    // Each platform renders an h2 heading.
    for (const label of [/macos/i, /windows/i, /linux/i]) {
      await expect(
        page.getByRole("heading", { name: label, level: 2 }).first(),
      ).toBeVisible();
    }

    await expect(
      page.locator("#mac").getByText(
        `curl -fsSL ${new URL(page.url()).origin}/install/mac | IOGRID_PAIR_CODE=YOUR-CODE sh`,
      ),
    ).toBeVisible();
    await expect(
      page.getByRole("link", { name: /sign in and get the command/i }),
    ).toHaveAttribute("href", "/onboard");
  });

  test("install page links the packages that are built", async ({ page }) => {
    await page.goto("/install", { waitUntil: "domcontentloaded" });
    const files = await page
      .locator('a[href^="https://releases.iogrid.org/latest/"]')
      .evaluateAll((links) =>
        links.map((l) => (l as HTMLAnchorElement).href.split("/").pop()),
      );
    expect(files.sort()).toEqual([
      "iogrid-darwin-amd64.pkg",
      "iogrid-darwin-arm64.pkg",
      "iogrid-linux-aarch64.rpm",
      "iogrid-linux-amd64.deb",
      "iogrid-linux-arm64.deb",
      "iogrid-linux-x86_64.rpm",
      "iogrid-windows-x64.msi",
    ]);
  });

  test("homepage nav points at the /vpn marketing page", async ({
    page,
  }) => {
    await page.goto("/", { waitUntil: "domcontentloaded" });

    // The restored Nav puts product links inside a Products <details>
    // dropdown that's closed by default. Click the summary to open it,
    // then click the /vpn link.
    await page.locator("summary", { hasText: /products/i }).first().click();
    const vpnLink = page.locator('a[href="/vpn"]').first();
    await expect(vpnLink).toBeVisible();

    await vpnLink.click();
    // /vpn is the consumer VPN marketing page (free 2 GB / Plus
    // $2.99 / Pro $4.99). The post-auth upgrade flow lives at
    // /vpn/upgrade. /install is the install matrix for the daemon.
    await expect(page).toHaveURL(/\/vpn$/);
    await expect(
      page.getByRole("heading", {
        name: /mesh vpn funded by enterprise customers/i,
        level: 1,
      }),
    ).toBeVisible();
  });

  test("non-existent page returns a 404 not a server crash", async ({
    page,
  }) => {
    const res = await page.goto("/does-not-exist-iogrid-test", {
      waitUntil: "domcontentloaded",
    });
    expect(res?.status()).toBe(404);
  });
});
