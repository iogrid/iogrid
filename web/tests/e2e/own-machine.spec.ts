import { randomBytes, randomUUID } from "node:crypto";
import { expect, test, type Page } from "@playwright/test";

import { ACTIVE, Machine, PAUSED, PROVIDERS } from "../machine";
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

/** The one-time code in the line that the website gives him. */
async function pairCode(page: Page): Promise<string> {
  await page.goto("/macs/new/get?system=mac");
  await page.getByRole("button", { name: "Get the line" }).click();
  const text = await page.getByTestId("install-command").innerText();
  return /IOGRID_PAIR_CODE='?([^\s']+)/.exec(text)![1]!;
}

test("an owner asks for our look at his Mac, reads the answer, pauses it, and takes it out", async ({
  page,
  context,
}, testInfo) => {
  test.skip(!PROVIDERS, "needs the services of with-backend.sh");
  test.slow();
  await signIn(context, { id: randomUUID(), email: "alice@example.com" });
  const command = () => pairCode(page);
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

  // A pause holds for every device, and only the website takes back what the website has set. The heartbeats
  // come in the order of a real Mac: its state is one behind what it has just heard. The page is faster than the
  // server, so a heartbeat may come before the press has arrived: then the next one hears of it.
  const heart = mac.heartbeats();
  const headline = page.getByRole("heading", { level: 1 });
  const atTheMac = /paused at the|iogridd resume/;
  expect(await heart.beat(ACTIVE)).toBe(false);
  const shared = page.getByRole("switch", { name: "Share Studio Mac" });
  await shared.click();
  await expect(headline).toHaveText("Studio Mac is paused.");
  await expect(shared).not.toBeChecked();
  await expect.poll(() => heart.beat(ACTIVE), { message: "it hears of the pause" }).toBe(true);
  expect(await heart.beat(PAUSED)).toBe(true);
  await page.reload();
  await expect(headline).toHaveText("Studio Mac is paused.");
  await expect(main).toContainText(/You paused it at .+\. It takes no work until you say so\./);
  await expect(main).not.toContainText(atTheMac);

  await shared.click();
  await expect(headline).not.toHaveText("Studio Mac is paused.");
  await expect.poll(() => heart.beat(PAUSED), { message: "it hears that it goes on" }).toBe(false);
  await page.waitForResponse((r) => r.url().includes("/api/home") && r.ok());
  await expect(headline).not.toHaveText("Studio Mac is paused.");
  await expect(main).not.toContainText(atTheMac);
  await expect(shared).toBeChecked();
  expect(await heart.beat(ACTIVE)).toBe(false);
  await page.reload();
  await expect(shared).toBeChecked();

  // One that was made at the Mac itself ends only there.
  await heart.beat(PAUSED);
  await page.reload();
  await expect(main).toContainText("It was paused at the Mac itself. It goes on only there");
  await expect(shared).toHaveCount(0);
  await heart.beat(ACTIVE);
  heart.end();
  await page.reload();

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

test("a computer that is set up again stands once on its owner's page", async ({ page, context }, testInfo) => {
  test.skip(!PROVIDERS, "needs the services of with-backend.sh");
  test.slow();
  await signIn(context, { id: randomUUID(), email: "bob@example.com" });
  // Each time a new key, as after the program was removed. The hardware is the same.
  const hardware = randomBytes(32).toString("hex");
  const setUp = async (key: string) => {
    const mac = new Machine(page.request, "Studio Mac", testInfo.outputPath(key), hardware);
    expect(await mac.pair(await pairCode(page))).toBe(200);
    return mac;
  };
  const once = async () => {
    await page.goto("/macs");
    await expect(page.getByRole("main")).toContainText("Studio Mac");
    await expect(page.getByRole("main")).not.toContainText("(2)");
    await expect(page.getByRole("switch", { name: /^Share Studio Mac/ })).toHaveCount(1);
  };

  const first = await setUp("first.key");
  const second = await setUp("second.key");
  expect(second.id).toBe(first.id);
  expect(await first.reports(MAC), "the old key").toBe(401);
  await second.reportIn(MAC);
  await once();

  await page.getByRole("button", { name: "Take it out Studio Mac" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Take it out" }).click();
  await expect(page.getByText("What it earned stays yours.")).toBeVisible();
  const third = await setUp("third.key");
  expect(third.id, "it comes back with its history").toBe(first.id);
  expect([401, 410]).toContain(await second.reports(MAC));
  await third.reportIn(MAC);
  await once();
});
