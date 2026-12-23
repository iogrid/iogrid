import { execFileSync } from "node:child_process";
import { randomUUID, sign } from "node:crypto";
import { readFileSync } from "node:fs";
import { test, expect, type Page } from "@playwright/test";

import { signIn } from "../session";

/**
 * E2E — add a machine (#859): sign in, get the command, the machine appears.
 *
 * The main test runs against a real gateway-bff and providers-svc, started by
 * with-backend.sh, and does over HTTP what the installed program does: pair
 * with a certificate request, then report in with its own credential.
 */
const PROVIDERS = process.env.PROVIDERS_SVC_URL;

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

test("a signed-in person adds a machine and sees it come online", async ({
  page,
  context,
}, testInfo) => {
  test.skip(!PROVIDERS, "needs the services of with-backend.sh");

  // Without a session: sign in first, then back to where one came from.
  await page.goto("/onboard");
  await expect(page).toHaveURL(/\/account\?callbackUrl=%2Fonboard$/);
  await signIn(context, user());
  await page.goto(new URL(page.url()).searchParams.get("callbackUrl")!);

  await expect(
    page.getByRole("heading", { name: "Add a machine", level: 1 }),
  ).toBeVisible();
  await page.getByRole("radio", { name: "Linux" }).check();
  const answer = page.waitForResponse((r) =>
    r.url().endsWith("/api/v1/provide/pairing-tokens"),
  );
  await page.getByRole("button", { name: "Get the command" }).click();
  expect((await answer).headers()["cache-control"]).toContain("no-store");

  const command = page.getByTestId("install-command");
  await expect(command).toHaveText(
    /^curl -fsSL https:\/\/iogrid\.org\/install\/linux \| sudo IOGRID_PAIR_CODE=\S+ sh$/,
  );
  const status = page.getByTestId("machine-status");
  await expect(status).toContainText("Waiting for your machine");
  const token = await shownToken(page);

  // The machine: "iogridd pair <token>" with a key of its own.
  const keyFile = testInfo.outputPath("machine.key");
  const csr = execFileSync(
    "openssl",
    [
      "req", "-new", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:prime256v1",
      "-nodes", "-keyout", keyFile, "-subj", "/CN=test-machine",
    ],
    { encoding: "utf8", stdio: ["ignore", "pipe", "ignore"] },
  );
  const pair = () =>
    page.request.post(`${PROVIDERS}/api/v1/providers/pair`, {
      data: { pairing_token: token, csr_pem: csr, display_name: "Test machine" },
    });
  const paired = await pair();
  expect(paired.status()).toBe(200);
  const { provider_id: id } = await paired.json();
  expect((await pair()).status(), "the token works once").toBe(403);

  await expect(status).toContainText(
    "Test machine belongs to your account now",
    { timeout: 10_000 },
  );

  // The program starts and keeps reporting in with the key it paired with.
  const credential = sign(
    "sha256",
    Buffer.from(`iogrid-provider-token:v1:${id}`),
    readFileSync(keyFile),
  ).toString("hex");
  await expect(async () => {
    const report = await page.request.post(
      `${PROVIDERS}/api/v1/providers/${id}/capabilities`,
      {
        headers: { authorization: `Bearer iogridp1.${id}.${credential}` },
        data: { supported_types: ["BANDWIDTH"] },
      },
    );
    expect(report.status()).toBe(200);
    await expect(status).toHaveText("Test machine is online.", {
      timeout: 1_000,
    });
  }).toPass({ timeout: 15_000 });
  await expect(command).toHaveCount(0);

  // The provider area knows the machine by its name.
  await page.getByRole("link", { name: "See your machines" }).click();
  await expect(page).toHaveURL(/\/provider$/);
  await expect(page.getByTestId("paired-machines-card")).toContainText(
    "Test machine",
  );
});

test("the pages fit a screen 360 pixels wide", async ({ page, context }) => {
  await signIn(context, user());
  await page.route("**/api/v1/provide/schedule", (r) =>
    r.fulfill({ json: { config: null, has_provider: false, providers: [] } }),
  );
  await page.route("**/api/v1/provide/pairing-tokens", (r) =>
    r.fulfill({
      status: 201,
      json: {
        token: "0123456789abcdef0123456789abcdef",
        expires_at: new Date(Date.now() + 1_800_000).toISOString(),
        expires_in: 1800,
      },
    }),
  );
  await page.setViewportSize({ width: 360, height: 740 });
  await page.goto("/onboard");
  await page.getByRole("button", { name: "Get the command" }).click();
  await expect(page.getByTestId("install-command")).toBeVisible();
  await expectNoSidewaysScroll(page);
  await page.goto("/install");
  await expectNoSidewaysScroll(page);
});

test("old links with a code lead to /onboard", async ({ page, context }) => {
  await signIn(context, user());
  for (const old of ["/onboard/ABC123", "/onboard/redirect?token=ABC123"]) {
    await page.goto(old);
    expect(new URL(page.url()).pathname).toBe("/onboard");
    await expect(
      page.getByRole("heading", { name: "Add a machine", level: 1 }),
    ).toBeVisible();
  }
});
