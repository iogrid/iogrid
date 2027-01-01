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
 *      where a signed-in person gets it (/macs/new/get).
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
      page.getByRole("link", { name: /sign in and get the line/i }),
    ).toHaveAttribute("href", "/macs/new/get");
  });

  test("install page links the packages that are built", async ({ page }) => {
    await page.goto("/install", { waitUntil: "domcontentloaded" });
    const files = await page
      .locator('a[href^="https://releases.iogrid.org/latest/"]')
      .evaluateAll((links) =>
        links.map((l) => (l as HTMLAnchorElement).href.split("/").pop()),
      );
    expect(files.sort()).toEqual([
      "iogrid-linux-aarch64.rpm",
      "iogrid-linux-amd64.deb",
      "iogrid-linux-arm64.deb",
      "iogrid-linux-x86_64.rpm",
      "iogrid-windows-x64.msi",
    ]);
  });

  test("the public page leads to the VPN, and that page to a mail for the devices that it is not there for", async ({ page }) => {
    await page.goto("/", { waitUntil: "domcontentloaded" });
    const vpn = page.getByRole("list", { name: "The five services" }).getByRole("listitem").filter({ hasText: "Go online from another country." });
    await expect(vpn).toContainText("Runs today, by invitation");
    await vpn.getByRole("link", { name: /^See the VPN/ }).click();
    await expect(page).toHaveURL(/\/vpn$/);
    await expect(page.getByRole("heading", { level: 1 })).toHaveText("Be somewhere else, in one tap.");
    await page.getByRole("link", { name: "Tell me when the VPN opens for Android" }).click();
    await expect(page).toHaveURL(/\/soon\/vpn$/);
    await expect(page.getByRole("heading", { level: 1 })).toHaveText("The VPN for more devices is not open yet.");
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
