import { randomUUID } from "node:crypto";
import { expect, test } from "@playwright/test";

import { Machine, PROVIDERS } from "../machine";
import { signIn } from "../session";

/**
 * E2E — an owner whose Mac was checked before the terms that name AI and programs (docs/adr/0019, 14) reads them once
 * and says yes or no. Against a real gateway-bff and providers-svc, started by with-backend.sh.
 */
const MAC = {
  supported_types: ["BANDWIDTH", "IOS_BUILD"],
  ios_build_enabled: true,
  platform: "macos",
  architecture: "arm64",
  os_version: "macOS 26.5.1 Tahoe",
  daemon_version: "0.1.10",
  total_memory_mib: 24576,
  cpu_model: "Apple M4",
  cpu_logical_cores: 10,
};

for (const yes of [true, false]) {
  test(`an owner from before says ${yes ? "yes" : "no"} to the new terms`, async ({ page, context }, testInfo) => {
    test.skip(!PROVIDERS, "needs the services of with-backend.sh");
    test.skip(process.env.IOGRID_PROGRAM_HAS_SWITCHES !== "true", "this website still has the older terms");
    test.slow();
    const owner = randomUUID();
    await signIn(context, { id: owner, email: "alice@example.com" });
    await page.goto("/macs/new/get?system=mac");
    await page.getByRole("button", { name: "Get the line" }).click();
    const line = await page.getByTestId("install-command").innerText();
    const mac = new Machine(page.request, "Studio Mac", testInfo.outputPath("mac.key"));
    expect(await mac.pair(/IOGRID_PAIR_CODE='?([^\s']+)/.exec(line)![1]!)).toBe(200);
    await mac.reportIn(MAC);

    const at = `${PROVIDERS}/internal/v1/providers/${mac.id}`;
    const headers = { authorization: `Bearer ${process.env.IOGRID_SERVICE_TOKEN}` };
    const asked = await page.request.post(`${at}/build-check`, { headers, data: { by: owner, terms_version: "2026-12-26" } });
    expect(asked.status()).toBe(204);
    const checked = await page.request.put(`${at}/build-trust`, { headers, data: { trusted: true, reason: "Fine.", by: randomUUID() } });
    expect(checked.status()).toBe(200);
    const mayHavePrograms = async () => (await (await page.request.get(`${at}/build-trust`, { headers })).json()).programs;
    expect(await mayHavePrograms()).toBe(false);

    await page.goto("/macs");
    const card = page.getByTestId("new-terms");
    await expect(card).toContainText("Your answer here switches nothing on.");
    await page.screenshot({ path: testInfo.outputPath("asked.png"), fullPage: true });
    await card.getByRole("button", { name: yes ? "I agree" : "No, leave it as it is" }).click();
    await expect(card).toHaveCount(0);
    expect(await mayHavePrograms()).toBe(yes);

    await page.reload();
    const later = page.getByRole("button", { name: "Agree to the new terms" });
    await expect(later).toHaveCount(yes ? 0 : 1);
    await expect(card, "asked once").toHaveCount(0);
    if (yes) return;
    await page.screenshot({ path: testInfo.outputPath("later.png"), fullPage: true });
    await later.click();
    await expect(later).toHaveCount(0);
    expect(await mayHavePrograms()).toBe(true);
  });
}
