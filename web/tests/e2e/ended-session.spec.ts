import { expect, test } from "@playwright/test";

import { signIn } from "../session";

/** E2E: the public pages tell somebody who is signed in from somebody whose browser only has the cookie of a session that is over. */
const user = { id: "00000000-0000-4000-8000-0000000000aa", email: "alice@example.com" };

test("a session that is over is none: the public pages lead to the sign-in", async ({ page, context }) => {
  await signIn(context, user, { idp: "of-before" }); // src/auth.config.ts takes no such session
  await page.goto("/soon/vpn");
  await expect(page.getByRole("link", { name: "Sign in", exact: true })).toHaveAttribute("href", "/in");
  await expect(page.getByRole("link", { name: "Open ioGrid" })).toHaveCount(0);
  await page.goto("/install");
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("Install ioGrid");

  await signIn(context, user);
  await page.goto("/soon/vpn");
  await page.getByRole("link", { name: "Open ioGrid" }).click();
  await expect(page).toHaveURL(/\/home$/);
});

test("whoever is signed in gets the line itself at /install, and the files where he asks for them", async ({ page, context }) => {
  await signIn(context, user);
  await page.goto("/install");
  await expect(page).toHaveURL(/\/macs\/new\/get$/);
  await page.goto("/macs/new/get?system=linux");
  await page.getByRole("link", { name: "the program as a file" }).click();
  await expect(page).toHaveURL(/\/install\?files#linux$/);
  await expect(page.locator("#linux").getByRole("link", { name: /amd64 \(\.deb\)/ })).toBeVisible();
});
