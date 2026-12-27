import { randomUUID } from "node:crypto";
import { test, expect, type Page } from "@playwright/test";

import { Machine, PROVIDERS } from "../machine";
import { signIn } from "../session";

/**
 * E2E — connect a Mac or a computer (#859): sign in, get the line, it appears.
 *
 * The main tests run against a real gateway-bff and providers-svc, started by
 * with-backend.sh; ../machine.ts does what the installed program does.
 */
const user = () => ({ id: randomUUID(), email: "alice@example.com" });

async function expectNoSidewaysScroll(page: Page) {
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - window.innerWidth,
  );
  expect(overflow, "the page is wider than the screen").toBeLessThanOrEqual(0);
}

/** Reads the token out of the command the page shows. */
async function shownToken(page: Page): Promise<string> {
  const text = await page.getByTestId("install-command").innerText();
  const token = /IOGRID_PAIR_CODE='?([^\s']+)/.exec(text)?.[1];
  expect(token, text).toBeTruthy();
  return token!;
}

/** Opens /macs/new/get, gets a line and returns its token. */
async function getCommand(page: Page): Promise<string> {
  await page.goto("/macs/new/get");
  await page.getByRole("button", { name: "Get the line" }).click();
  return shownToken(page);
}

test("a person connects a computer, signing in on the way, and sees it appear", async ({
  page,
  context,
}, testInfo) => {
  test.skip(!PROVIDERS, "needs the services of with-backend.sh");

  // Without a session: sign in first, then back to where one came from.
  await page.goto("/macs/new");
  await page.getByRole("link", { name: /^A Linux computer/ }).click();
  await page.getByRole("link", { name: "Connect my Linux computer" }).click();
  await expect(page).toHaveURL(/\/in\?to=%2Fmacs%2Fnew%2Fget%3Fsystem%3Dlinux$/);
  await signIn(context, user());
  await page.goto(new URL(page.url()).searchParams.get("to")!);

  await expect(
    page.getByRole("heading", { name: "Connect this computer", level: 1 }),
  ).toBeVisible();
  await expect(page.getByRole("radio", { name: "Linux" })).toBeChecked();
  const answer = page.waitForResponse((r) =>
    r.url().endsWith("/api/v1/provide/pairing-tokens"),
  );
  await page.getByRole("button", { name: "Get the line" }).click();
  expect((await answer).headers()["cache-control"]).toContain("no-store");

  const command = page.getByTestId("install-command");
  const site = new URL(page.url()).origin;
  await expect(command).toHaveText(
    new RegExp(`^curl -fsSL ${site}/install/linux \\| IOGRID_PAIR_CODE=\\S+ sh$`),
  );
  const status = page.getByTestId("machine-status");
  await expect(status).toContainText("We wait for your computer");
  const token = await shownToken(page);

  const machine = new Machine(
    page.request,
    "Test machine",
    testInfo.outputPath("machine.key"),
  );
  expect(await machine.pair(token)).toBe(200);
  const id = machine.id;
  expect(await machine.pair(token), "the answer was lost: it asks again").toBe(200);
  expect(machine.id, "and is the same machine").toBe(id);
  const other = new Machine(page.request, "Other", testInfo.outputPath("other.key"));
  expect(await other.pair(token), "the token is for one machine").toBe(403);
  await expect(status).toContainText(
    "Test machine is in your account. We wait for its first sign.",
    { timeout: 10_000 },
  );
  await machine.reportIn();
  await expect(status).toHaveText("Test machine is connected.", {
    timeout: 10_000,
  });
  await expect(command).toHaveCount(0);

  // It has a page of its own, under its name.
  await page.getByRole("link", { name: "See what it does" }).click();
  await expect(page).toHaveURL(new RegExp(`/macs/${id}$`));
  await expect(page.getByRole("heading", { level: 1 })).toContainText("Test machine");
});

test("two commands at once, one of them on a machine that is online already", async ({
  page,
  context,
}, testInfo) => {
  test.skip(!PROVIDERS, "needs the services of with-backend.sh");
  test.slow(); // five answers of a page that asks every five seconds
  await signIn(context, user());

  // In the account and online, as the first test does it.
  const known = new Machine(page.request, "Desk", testInfo.outputPath("a.key"));
  expect(await known.pair(await getCommand(page))).toBe(200);
  await known.reportIn();
  await expect(page.getByTestId("machine-status")).toHaveText(
    "Desk is connected.",
    { timeout: 10_000 },
  );

  const other = await context.newPage();
  const again = await getCommand(page);
  const second = await getCommand(other);
  const status = page.getByTestId("machine-status");
  const otherStatus = other.getByTestId("machine-status");

  // A new machine with the same host name, with the second command.
  const twin = new Machine(page.request, "Desk", testInfo.outputPath("b.key"));
  expect(await twin.pair(second)).toBe(200);
  await twin.reportIn();
  await other.bringToFront();
  await expect(otherStatus).toHaveText("Desk (2) is connected.", {
    timeout: 10_000,
  });

  // The known machine still reports in, but has not used the first command.
  await known.reportIn();
  await page.bringToFront();
  await page.waitForResponse((r) => r.url().includes("/pairing-tokens/"));
  await expect(status).toContainText("We wait for your computer");

  // It uses it, and its program has to report in again.
  const id = known.id;
  expect(await known.pair(again)).toBe(200);
  expect(known.id, "it is the same machine").toBe(id);
  await expect(status).toContainText("Desk is in your account.", {
    timeout: 10_000,
  });
  await known.reportIn();
  await expect(status).toHaveText("Desk is connected.", { timeout: 10_000 });
});

test("the pages fit a screen 360 pixels wide", async ({ page, context }) => {
  await signIn(context, user());
  await page.route("**/api/v1/provide/pairing-tokens/the-id", (r) =>
    r.fulfill({
      json: { state: "online", machine: { id: "m1", name: "a-long-host-name.".repeat(6) } },
    }),
  );
  await page.route("**/api/v1/provide/pairing-tokens", (r) =>
    r.fulfill({
      status: 201,
      json: {
        id: "the-id",
        token: "0123456789abcdef0123456789abcdef",
        expires_at: new Date(Date.now() + 1_800_000).toISOString(),
        expires_in: 1800,
      },
    }),
  );
  await page.setViewportSize({ width: 360, height: 740 });
  for (const path of ["/macs/new", "/macs/new/gets", "/macs/new/small", "/macs/new/get?system=mac"]) {
    await page.goto(path);
    await expectNoSidewaysScroll(page);
  }
  await page.getByRole("button", { name: "Get the line" }).click();
  await expect(page.getByTestId("install-command")).toBeVisible();
  await expectNoSidewaysScroll(page);
  await expect(page.getByText("What happens now")).toBeVisible({
    timeout: 10_000,
  });
  await expectNoSidewaysScroll(page);
  await page.goto("/install");
  await expectNoSidewaysScroll(page);
});

test("old links with a code lead to the page with the line", async ({ page, context }) => {
  await signIn(context, user());
  for (const old of ["/mac", "/onboard", "/onboard/ABC123", "/onboard/redirect?token=ABC123"]) {
    await page.goto(old);
    expect(new URL(page.url()).pathname).toBe("/macs/new/get");
    await expect(
      page.getByRole("button", { name: "Get the line" }),
    ).toBeVisible();
  }
});
