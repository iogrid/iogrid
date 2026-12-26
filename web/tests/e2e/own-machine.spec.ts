import { randomUUID } from "node:crypto";
import { expect, test } from "@playwright/test";

import { Machine, PROVIDERS } from "../machine";
import { signIn } from "../session";

/**
 * E2E — what an owner does with his Mac (ADR 0003, docs/RUNBOOKS.md 7.4): he asks ioGrid to check
 * it, reads the answer, removes it and adds it again. Against a real gateway-bff and
 * providers-svc, started by with-backend.sh. workloads-svc is not there, so the page has to do
 * without what the Mac says about its orders, and the removal has to stand without it.
 */
const MAC = {
  supported_types: ["BANDWIDTH", "IOS_BUILD"],
  ios_build_enabled: true,
  platform: "macos",
  architecture: "arm64",
  os_version: "macOS 26.5.1 Tahoe",
  daemon_version: "0.1.7",
  total_memory_mib: 24576,
  cpu_model: "Apple M4",
  cpu_logical_cores: 10,
};

test("an owner asks for the check of his Mac, reads the answer, and removes it", async ({
  page,
  context,
}, testInfo) => {
  test.skip(!PROVIDERS, "needs the services of with-backend.sh");
  test.slow();
  await signIn(context, { id: randomUUID(), email: "alice@example.com" });
  const command = async () => {
    await page.goto("/onboard");
    await page.getByRole("button", { name: "Get the command" }).click();
    const text = await page.getByTestId("install-command").innerText();
    return /IOGRID_PAIR_CODE='?([^\s']+)/.exec(text)![1]!;
  };
  const answer = async (trusted: boolean, reason: string) => {
    const said = await page.request.put(`${PROVIDERS}/internal/v1/providers/${mac.id}/build-trust`, {
      headers: { authorization: `Bearer ${process.env.IOGRID_SERVICE_TOKEN}` },
      data: { trusted, reason, by: randomUUID() },
    });
    expect(said.status()).toBe(200);
  };
  const mac = new Machine(page.request, "Studio Mac", testInfo.outputPath("mac.key"));
  expect(await mac.pair(await command())).toBe(200);
  await mac.reportIn(MAC);

  await page.goto("/provider");
  const card = page.getByTestId("paired-machines-card");
  const check = page.getByTestId("build-check");
  await expect(check).toContainText("Not checked yet. Private apps and phones come only after ioGrid has checked it.");
  await check.getByRole("button", { name: "Ask for the check" }).click();
  await expect(check).toContainText("You asked for the check on");
  await expect(check.getByRole("button")).toHaveCount(0);

  await answer(false, "The disk is nearly full.");
  await page.reload();
  await expect(check).toContainText("ioGrid has looked at it and said no: The disk is nearly full.");
  await check.getByRole("button", { name: "Ask again" }).click();
  await expect(check).toContainText("You asked for the check on");
  await answer(true, "Fine now.");
  await page.reload();
  await expect(check).toContainText("Checked by ioGrid.");

  await card.getByRole("button", { name: "Remove this machine: Studio Mac" }).click();
  await expect(card.getByRole("heading", { name: "Remove Studio Mac from your account?" })).toBeFocused();
  await card.getByRole("button", { name: "Remove it" }).click();
  await expect(card).toHaveCount(0);
  await expect(page.getByText("What it has earned stays yours.")).toBeVisible();
  // Its program still runs, and nobody lets it in.
  expect([401, 410]).toContain(await mac.reports(MAC));

  const id = mac.id;
  expect(await mac.pair(await command())).toBe(200);
  expect(mac.id, "it is the same machine").toBe(id);
  await mac.reportIn(MAC);
  await page.goto("/provider");
  await expect(check, "nobody has checked it since").toContainText("Not checked yet.");
  await expect(check.getByRole("button", { name: "Ask for the check" })).toBeVisible();
});
