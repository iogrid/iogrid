import { expect, test } from "@playwright/test";

import type { Phone } from "../../src/lib/phones";
import { signIn } from "../session";

/** E2E: the address of a phone without its workspace, as somebody sends it on. The page finds the workspace, asks each one once, and writes it into the address. */
const id = "a".repeat(32);
const own = "11111111-2222-4333-8444-555555555555";
const team = "22222222-3333-4444-8555-666666666666";
const phone: Phone = { id, name: "My iPhone", app: "Shop", platform: "ios", stays: true, state: "paused" };

test("the phone of a team opens by its address alone", async ({ page, context }) => {
  await signIn(context, { id: "00000000-0000-4000-8000-0000000000aa", email: "alice@example.com" });
  await context.route("**/api/customer/workspaces/init", (route) =>
    route.fulfill({ json: { person: "p", workspace_id: own, workspaces: [{ id: own, name: "alice", own: true }, { id: team, name: "team" }] } }),
  );
  const asked: (string | null)[] = [];
  await context.route(`**/api/v1/customer/phones/${id}?*`, (route) => {
    const workspace = new URL(route.request().url()).searchParams.get("workspace_id");
    asked.push(workspace);
    return workspace === team ? route.fulfill({ json: phone }) : route.fulfill({ status: 404, json: { error: "workspace_not_found" } });
  });

  await page.goto(`/phone/${id}`);
  await expect(page.getByText("My iPhone is ready to open.").first()).toBeVisible();
  await expect(page).toHaveURL(new RegExp(`/phone/${id}\\?workspace=${team}$`));
  expect(asked.filter((workspace) => workspace !== team)).toEqual([own]);

  // It is the address of the phone from now on: nobody has to look for it again.
  asked.length = 0;
  await page.reload();
  await expect(page.getByText("My iPhone is ready to open.").first()).toBeVisible();
  expect(asked).not.toContain(own);
});
