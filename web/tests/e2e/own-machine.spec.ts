import { randomUUID } from "node:crypto";
import { expect, test } from "@playwright/test";

import { Machine, PROVIDERS } from "../machine";
import { signIn } from "../session";

/**
 * E2E — what an owner does with his Mac (ADR 0003, docs/RUNBOOKS.md 7.4): he asks ioGrid to look
 * at it, reads the answer, pauses it, takes it out and connects it again. Against a real gateway-bff and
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

test("an owner asks for our look at his Mac, reads the answer, pauses it, and takes it out", async ({
  page,
  context,
}, testInfo) => {
  test.skip(!PROVIDERS, "needs the services of with-backend.sh");
  test.slow();
  await signIn(context, { id: randomUUID(), email: "alice@example.com" });
  const command = async () => {
    await page.goto("/macs/new/get?system=mac");
    await page.getByRole("button", { name: "Get the line" }).click();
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

  await page.goto("/macs");
  const main = page.getByRole("main");
  const check = page.getByTestId("ask-us");
  await expect(main).toContainText("Phones and private apps come only to a Mac that ioGrid has looked at.");
  await check.getByRole("button", { name: /^Ask us to look/ }).click();
  await expect(check).toHaveCount(0);

  await answer(false, "The disk is nearly full.");
  await page.reload();
  // workloads-svc does not say what it does now, so the answer stands in the small print of its card.
  await check.getByRole("button", { name: /^Ask us to look again/ }).click();
  await expect(check).toHaveCount(0);
  await answer(true, "Fine now.");
  await page.reload();
  await page.getByText("What this Mac is").click();
  await expect(main).toContainText("phones and private apps may run on it");

  // A pause holds for every device, and only the website takes back what the website has set.
  await page.getByRole("button", { name: "Pause Studio Mac" }).click();
  const headline = page.getByRole("heading", { level: 1 });
  await expect(headline).toHaveText("Studio Mac is paused.");
  await expect(page.getByRole("button", { name: "Pause Studio Mac" })).toHaveCount(0);
  await page.reload();
  await expect(headline).toHaveText("Studio Mac is paused.");
  await expect(main).toContainText("You paused it");
  await page.getByRole("button", { name: "Go on Studio Mac" }).click();
  await expect(headline).not.toHaveText("Studio Mac is paused.");
  await page.reload();
  await expect(page.getByRole("button", { name: "Pause Studio Mac" })).toBeVisible();

  await page.getByRole("button", { name: "Take it out Studio Mac" }).click();
  const question = page.getByRole("dialog", { name: "Take Studio Mac out of ioGrid?" });
  await expect(question.getByRole("button", { name: "Keep it" })).toBeFocused();
  await question.getByRole("button", { name: "Take it out" }).click();
  await expect(page.getByText("What it earned stays yours.")).toBeVisible();
  await expect(page).toHaveURL(/\/home$/);
  // Its program still runs, and nobody lets it in.
  expect([401, 410]).toContain(await mac.reports(MAC));

  const id = mac.id;
  expect(await mac.pair(await command())).toBe(200);
  expect(mac.id, "it is the same machine").toBe(id);
  await mac.reportIn(MAC);
  await page.goto("/macs");
  await expect(check.getByRole("button", { name: /^Ask us to look/ }), "nobody has looked at it since").toBeVisible();
});
