import { randomUUID } from "node:crypto";
import { test, expect } from "@playwright/test";

import { Machine, PROVIDERS } from "../machine";
import { signIn } from "../session";

/**
 * E2E — the form on /provider/schedule is saved by the real gateway-bff and
 * providers-svc (with-backend.sh) and comes back as it was.
 */
test("the schedule is saved and read back", async ({
  page,
  context,
}, testInfo) => {
  test.skip(!PROVIDERS, "needs the services of with-backend.sh");
  await signIn(context, { id: randomUUID(), email: "alice@example.com" });
  const issued = await page.request.post("/api/v1/provide/pairing-tokens");
  const machine = new Machine(page.request, "Desk", testInfo.outputPath("key"));
  expect(await machine.pair((await issued.json()).token)).toBe(200);

  const hour = (name: string) => page.getByRole("button", { name });
  const save = async () => {
    const answer = page.waitForResponse(
      (r) => r.request().method() === "POST" && r.url().endsWith("/schedule"),
    );
    await page.getByTestId("save-button").click();
    expect((await answer).status(), await (await answer).text()).toBe(200);
    await expect(
      page.getByText("Schedule saved. Your machines do not receive it yet."),
    ).toBeVisible();
    await page.reload();
  };

  await page.goto("/provider/schedule");
  await expect(hour("Mon 0:00 enabled")).toBeVisible();
  await save(); // the full week
  await expect(hour("Sun 23:00 enabled")).toBeVisible();

  await hour("Mon 0:00 enabled").click();
  await hour("Wed 23:00 enabled").click();
  await save();
  for (const name of [
    "Mon 0:00 disabled",
    "Mon 23:00 enabled",
    "Tue 0:00 enabled",
    "Tue 23:00 enabled",
    "Wed 22:00 enabled",
    "Wed 23:00 disabled",
    "Sun 23:00 enabled",
  ]) {
    await expect(hour(name)).toBeVisible();
  }
});
