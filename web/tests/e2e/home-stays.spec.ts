import { expect, test } from "@playwright/test";

import type { HomeAnswer, HomeMac } from "../../src/lib/home/answer";
import type { Phone } from "../../src/lib/phones";
import { signIn } from "../session";

/**
 * E2E: the answer of Home takes two or three seconds, and by then somebody is about to press. Whoever was here
 * before finds the balance and its two buttons where they were the last time, and the answer does not move them.
 */
const sum = (grid: number) => ({ amount: String(BigInt(grid) * 1_000_000_000n), builds: grid ? 1 : 0 });

const mac: HomeMac = {
  id: "33333333-3333-4333-8333-333333333333",
  name: "Desk",
  mac: true,
  state: "checked",
  now: [],
  about: { does: { iphone: true, android: false, connection: false }, hears: true, older: false, traffic: 0 },
};
const phone: Phone = { id: "a".repeat(32), name: "My iPhone", app: "Shop", platform: "ios", stays: true, state: "paused" };

const home = (macs: HomeMac[], phones: Phone[]): HomeAnswer => ({
  as_of: new Date().toISOString(),
  missing: {},
  balance: {
    books: {
      available: sum(178).amount,
      reserved: "0",
      frozen: false,
      price_per_minute: "500000000",
      low: false,
      lines: [{ id: 1, at: new Date().toISOString(), kind: "topup", amount: sum(178).amount, test: true }],
    },
    now: null,
  },
  earnings: {
    network: "devnet", share: 85, earned: sum(0), held: sum(0), waiting: sum(0), payable: sum(0), in_payout: sum(0), paid: sum(0), stopped: false, payouts: [],
  },
  macs,
  phones: { phones, platforms: ["ios"] },
});

for (const width of [390, 1280]) {
  for (const [what, macs, phones] of [
    ["a Mac and a phone", [mac], [phone]],
    ["a Mac and no phone", [mac], []],
    ["a phone and no Mac", [], [phone]],
  ] as [string, HomeMac[], Phone[]][]) {
    test(`Home with ${what} stays where it was, ${width} pixels wide`, async ({ page, context }) => {
      await page.setViewportSize({ width, height: 844 });
      await signIn(context, { id: "00000000-0000-4000-8000-0000000000aa", email: "alice@example.com" });
      const id = "11111111-2222-4333-8444-555555555555";
      await context.route("**/api/customer/workspaces/init", (route) =>
        route.fulfill({ json: { person: "p", workspace_id: id, workspaces: [{ id, name: "alice", own: true }] } }),
      );
      let answered = Promise.resolve();
      await context.route("**/api/home?*", async (route) => {
        await answered;
        await route.fulfill({ json: home(macs, phones) }).catch(() => {});
      });
      const buy = page.getByRole("link", { name: "Buy", exact: true });
      const balance = page.getByTestId("balance");
      const rested = async () => {
        await page.evaluate(() => document.fonts.ready.then(() => undefined));
        return buy.boundingBox();
      };

      await page.goto("/home");
      await expect(balance).toHaveText("178");
      const last = await rested();

      let answer = () => {};
      answered = new Promise((go) => (answer = go));
      await page.reload();
      await expect(page.getByText("One moment, we look it up")).toBeVisible();
      await expect.poll(rested, { message: "it stands there before the answer" }).toEqual(last);
      answer();
      await expect(balance).toHaveText("178");
      expect(await rested(), "and after it").toEqual(last);
    });
  }
}
