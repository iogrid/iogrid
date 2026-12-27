import { expect, test } from "@playwright/test";

import type { HomeAnswer, HomeMac } from "../../src/lib/home/answer";
import type { Phone } from "../../src/lib/phones";
import type { RunningNow } from "../../src/lib/types";
import { signIn } from "../session";

/**
 * E2E: the answer of Home takes two or three seconds, and by then somebody is about to press. The two buttons under
 * his balance stand from the first picture on where the answer leaves them, whatever is on the two sides. For somebody
 * who has nothing yet the same is in tests/demo/wallet.journey.ts.
 */
const sum = (grid: number) => ({ amount: String(BigInt(grid) * 1_000_000_000n), builds: grid ? 1 : 0 });

const mac = (more: Partial<HomeMac> = {}): HomeMac => ({
  id: "33333333-3333-4333-8333-333333333333",
  name: "Desk",
  mac: true,
  state: "checked",
  now: [],
  about: { does: { iphone: true, android: false, connection: false }, hears: true, older: false, traffic: 0 },
  ...more,
});
const phone = (more: Partial<Phone> = {}): Phone => ({ id: "a".repeat(32), name: "My iPhone", app: "Shop", platform: "ios", stays: true, state: "paused", ...more });

/** What of somebody else runs on a Mac. */
const works = (id: string, name: string) => {
  const run: RunningNow = { build_id: id, provider_id: id, phone: true, minutes: 12, charged: sum(6).amount, own: false };
  return mac({ id, name, state: "works", now: [run] });
};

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

const ROSETTA = "Apple's Rosetta is not on this Mac; `softwareupdate --install-rosetta` brings it";
for (const [what, macs, phones] of [
  ["a Mac and a phone", [mac()], [phone()]],
  ["a Mac and no phone", [mac()], []],
  ["a phone and no Mac", [], [phone()]],
  ["a Mac with a long name that needs its owner", [mac({ name: "The Mac mini in the living room", state: "refused", why: ROSETTA })], [phone()]],
  ["two Macs that earn and two open phones", [works("1", "Desk"), works("2", "Studio")], [phone({ state: "running" }), phone({ id: "b".repeat(32), name: "My second iPhone", state: "running" })]],
] as [string, HomeMac[], Phone[]][]) {
  test(`Home with ${what}: the answer does not move the buttons under the balance`, async ({ page, context }) => {
    await signIn(context, { id: "00000000-0000-4000-8000-0000000000aa", email: "alice@example.com" });
    const id = "11111111-2222-4333-8444-555555555555";
    await context.route("**/api/customer/workspaces/init", (route) =>
      route.fulfill({ json: { person: "p", workspace_id: id, workspaces: [{ id, name: "alice", own: true }] } }),
    );
    let answered: Promise<void>;
    await context.route("**/api/home?*", async (route) => {
      await answered;
      await route.fulfill({ json: home(macs, phones) }).catch(() => {});
    });
    const places = async () => {
      await page.evaluate(() => document.fonts.ready.then(() => undefined));
      return Promise.all(["Buy", "Send"].map((name) => page.getByRole("link", { name, exact: true }).boundingBox()));
    };
    for (const width of [360, 390, 1000, 1280]) {
      await page.setViewportSize({ width, height: 844 });
      let answer = () => {};
      answered = new Promise((go) => (answer = go));
      await page.goto("/home");
      await expect(page.getByText("One moment, we look it up")).toBeVisible();
      const before = await places();
      answer();
      await expect(page.getByTestId("balance")).toHaveText("178");
      expect(await places(), `${width} pixels wide`).toEqual(before);
    }
  });
}
