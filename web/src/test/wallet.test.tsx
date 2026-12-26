/**
 * One wallet: what was bought and what was earned, one sum, at the top of each page and on the page Wallet.
 * It never says a sum of which a part is missing, and never tells an owner that his earned tokens pay for a
 * phone before the server does.
 */
import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Billing } from "@/app/customer/billing/billing";
import { Start } from "@/app/customer/start";
import { WalletLink } from "@/components/layout/wallet-link";
import * as api from "@/lib/api";
import { ApiError, type ApiClient } from "@/lib/api";
import type { OwnerEarnings } from "@/lib/types";
import { sumOf, WalletProvider } from "@/lib/wallet";

const HIS = "22222222-2222-4222-8222-222222222222";
const COMPANY = "33333333-3333-4333-8333-333333333333";
const PERSON = "11111111-1111-4111-8111-111111111111";
let chosen = HIS;
vi.mock("@/lib/use-workspace", () => ({
  useWorkspace: () => ({ id: chosen, error: null, person: PERSON, all: [{ id: HIS, name: "his", own: true }, { id: COMPANY, name: "a company" }] }),
  useWorkspaceLink: () => (href: string) => (chosen === HIS ? href : `${href}?workspace=${chosen}`),
}));
vi.mock("next/navigation", () => ({ useSearchParams: () => new URLSearchParams(), usePathname: () => "/customer/billing" }));
vi.mock("next-auth/react", () => ({ signOut: vi.fn() }));

const grid = (n: number) => String(BigInt(Math.round(n * 1000)) * 1_000_000n);
const sum = (amount: number, builds = 1) => ({ amount: grid(amount), builds });
const earnings = (more: Partial<OwnerEarnings> = {}): OwnerEarnings => ({
  network: "devnet",
  share: 85,
  earned: sum(78, 4),
  held: sum(0, 0),
  waiting: sum(8),
  payable: sum(70),
  in_payout: sum(0, 0),
  paid: sum(0, 0),
  stopped: false,
  paying_out: { from: grid(1), every_seconds: 600 },
  payouts: [],
  ...more,
});
const bought = (more: object = {}) => ({
  available: grid(100),
  reserved: "0",
  frozen: false,
  price_per_minute: grid(0.5),
  low: false,
  lines: [{ id: 1, at: "2026-12-26T12:51:00Z", kind: "topup", amount: grid(100), test: true }],
  ...more,
});
const build = (n: number, at: string, amount: number, state: string) => ({
  build_id: String(n).repeat(32),
  provider_id: "p",
  minutes: 4,
  amount: grid(amount),
  paid: "0",
  state,
  running: false,
  closed_at: at,
  payable_from: at,
});

const no = new ApiError(503, "unavailable", "");
let answers: Record<string, unknown>;
const get = vi.fn(async (path: string) => {
  const answer = answers[path.split("?")[0]!];
  if (answer === undefined) throw no;
  if (answer instanceof Error) throw answer;
  return answer;
});
const put = vi.fn<(path: string, body: unknown) => Promise<unknown>>(async () => {
  throw no;
});
const BALANCE = "/api/v1/customer/billing/balance";
const EARNED = "/api/v1/provide/earnings";

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  chosen = HIS;
  answers = {
    [BALANCE]: bought(),
    [EARNED]: earnings(),
    [`${EARNED}/builds`]: { builds: [], more: false },
    [`${EARNED}/wallet`]: { network: "devnet", wallet: null, connects_ping: true },
    "/api/v1/customer/phones": { phones: [], platforms: ["ios"] },
  };
  vi.spyOn(api, "browserApi").mockReturnValue({ get, put } as unknown as ApiClient);
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.restoreAllMocks();
  get.mockClear();
  put.mockClear();
});

const passes = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));
/** As the shell has it: the top of the page, and the page. */
async function open() {
  const page = render(
    <WalletProvider>
      <WalletLink />
      <Start workspace={chosen} />
      <Billing />
    </WalletProvider>,
  );
  await passes(0);
  await passes(0);
  return page;
}
const top = () => screen.getByTestId("wallet-link");
const parts = () => screen.queryAllByTestId("part").map((p) => p.textContent);

/** What build-gateway says of the balance: so many minutes for the phones that are open, and for one more. */
const counted = (balance: number, held: number, minutes: { open?: number; phone: number }) => ({
  balance: grid(balance),
  available: grid(balance - held),
  reserved: grid(held),
  used: "0",
  frozen: false,
  minutes,
  runs: minutes.open === undefined ? [] : [{ id: "r", phone: true, minutes: 1, amount: grid(0.5), since: "2026-12-26T12:59:00Z" }],
});
const CREDIT = "/api/v1/customer/credit";

describe("one wallet", () => {
  it("says beside the sum for how long the bought tokens are, with both prices of a phone", async () => {
    answers[CREDIT] = counted(100, 0, { phone: 9_020 });
    await open();
    expect(screen.getByTestId("available")).toHaveTextContent("178 GRID");
    const both = "for 6 days without a pause of a phone of “My phones”, or for 200 minutes of an iPhone build.";
    expect(parts()[0]).toBe(`Bought100 GRIDFor phones and builds: enough ${both}`);
    expect(screen.getByTestId("start")).toHaveTextContent(`100 GRID of them pay for phones and builds: enough ${both}`);
    // As soon as earned tokens can be used too, one sentence is right for all of them.
    cleanup();
    answers[BALANCE] = bought({ available: grid(170) });
    answers[EARNED] = earnings({ payable: sum(0, 0), in_balance: grid(70) });
    answers[CREDIT] = counted(170, 0, { phone: 16_020 });
    await open();
    expect(screen.getByTestId("balance")).toHaveTextContent("Enough for 11 days without a pause of a phone of “My phones”, or for 340 minutes of an iPhone build.");
    expect(screen.getByTestId("start")).toHaveTextContent("Enough for 11 days without a pause");
  });

  const HOUR = 3_600_000;
  const priced = (more: object = {}) => ({
    price_per_minute: grid(0.5), low_price_per_minute: grid(0.01), first_minutes: 20, first_minutes_left: 0,
    day_ends_at: new Date(Date.now() + HOUR).toISOString(), minutes: 40, storage_per_day: "0", storage_gb: 0, gb_day: grid(0.1), ...more,
  });
  it.each([
    ["a phone is on its low price", 0.4, {}, {}, "Open a phone"],
    ["its day has not begun, so its next minute has the first price", 0.4, {}, { first_minutes_left: 20, day_ends_at: undefined, minutes: 0 }, "Buy tokens"],
    ["it is on his own Mac, which costs nothing", 0, {}, { free: true }, "Open a phone"],
    ["not even one cheap minute is left", 0.009, {}, { minutes: 0 }, "Buy tokens"],
    ["the only one on its low price is deleted", 0.4, { state: "deleted" }, {}, "Buy tokens"],
  ])("leads to a phone or to more tokens as the card of the phone does: %s", async (_, has, state, cost, leads) => {
    chosen = COMPANY; // nothing earned beside it
    answers[BALANCE] = bought({ available: grid(has) });
    const phone = { id: "a".repeat(32), name: "Shop", app: "Shop", platform: "android", stays: true, state: "paused", ...state, cost: priced(cost) };
    const credit = { balance: grid(has), available: grid(has), frozen: false, prices_per_minute: { android: grid(0.5) } };
    answers["/api/v1/customer/phones"] = { phones: [phone], platforms: ["android"], limit: 10, credit };
    await open();
    const start = within(screen.getByTestId("start"));
    expect(start.queryAllByRole("link", { name: /^(Open a phone|Buy tokens)$/ }).map((l) => l.textContent)).toEqual([leads]);
    expect(within(screen.getByTestId("balance")).queryAllByRole("link", { name: "Open a phone" })).toHaveLength(leads === "Open a phone" ? 1 : 0);
  });

  it("warns by the minutes that the service counts, and says which tokens it means", async () => {
    // 5 GRID are ten minutes of a first price, and 500 of a low one.
    answers[BALANCE] = bought({ available: "0", reserved: grid(5) });
    answers[CREDIT] = counted(5, 5, { open: 500, phone: 10 });
    await open();
    expect(screen.queryByTestId("low")).toBeNull();
    cleanup();
    answers[CREDIT] = counted(5, 5, { open: 12, phone: 10 });
    await open();
    expect(screen.getByTestId("low")).toHaveTextContent("Your tokens for phones are enough for 12 minutes more. A phone is paused when they are used up");
    cleanup();
    answers[CREDIT] = counted(5, 5, { open: 0, phone: 0 });
    await open();
    expect(screen.getByTestId("low")).toHaveTextContent("Your tokens for phones are nearly used up.");
  });

  it("puts days of saved data into one line, but not across what he earned or was paid between them", async () => {
    const day = (id: number, at: string) => ({ id, at, kind: "storage", amount: `-${grid(0.1)}`, phone: true, gb: 1 });
    answers[BALANCE] = bought({
      lines: [
        day(9, "2026-12-26T06:00:00Z"),
        day(8, "2026-12-25T06:00:00Z"),
        // here a build has ended
        day(7, "2026-12-24T06:00:00Z"),
        day(6, "2026-12-23T06:00:00Z"),
        // here he was paid
        day(5, "2026-12-22T06:00:00Z"),
        // this one stands with his builds, and separates nothing
        { id: 4, at: "2026-12-21T12:00:00Z", kind: "earned", amount: grid(8) },
        day(3, "2026-12-21T06:00:00Z"),
      ],
    });
    answers[`${EARNED}/builds`] = { builds: [build(1, "2026-12-24T12:00:00Z", 8, "payable")], more: false };
    answers[EARNED] = earnings({
      payouts: [{ id: "a", wallet: "7cVfgArCheMR6Cs4t6vz5rfnqd56vZq4ndaBrY5xhcpb", builds: 1, amount: grid(3), created_at: "2026-12-22T12:00:00Z", paid_at: "2026-12-22T12:01:00Z", signature: "sig" }],
    });
    await open();
    const rows = within(screen.getByTestId("history")).getAllByRole("listitem").map((r) => r.textContent!.replace(/\s/g, " "));
    expect(rows).toEqual([
      expect.stringMatching(/^What is saved in your phones, kept for 2 days.*−0\.2 GRID$/),
      expect.stringMatching(/^Earned with your Mac, 4 minutes.*\+8 GRID$/),
      expect.stringMatching(/^What is saved in your phones, kept for 2 days.*−0\.2 GRID$/),
      expect.stringMatching(/^Paid out to your own wallet that ends in hcpb.*−3 GRID$/),
      expect.stringMatching(/^What is saved in your phones, kept for 2 days.*−0\.2 GRID$/),
    ]);
  });

  it("shows what he has bought and earned as one sum, everywhere the same", async () => {
    await open();
    expect(top()).toHaveAccessibleName("Wallet 178 GRID");
    expect(top()).toHaveAttribute("href", "/customer/billing");
    expect(screen.getByTestId("available")).toHaveTextContent("178 GRID");
    expect(screen.getByTestId("tokens")).toHaveTextContent("178 GRID");
    expect(screen.getByTestId("start")).toHaveTextContent("100 GRID of them pay for phones and builds: enough for 200 minutes");
    const [first, second, ...rest] = parts();
    expect(rest).toEqual([]);
    expect(first).toMatch(/^Bought100 GRIDFor phones and builds: enough for 200 minutes of an iPhone in your browser/);
    expect(second).toMatch(/^Earned with your Mac78 GRID/);
    expect(second).toContain("Connect your own wallet, and they are paid out to it by themselves. They do not pay for phones and builds yet.");
    expect(screen.getByRole("heading", { name: "Send to my own wallet" })).toBeVisible();
    // One reading for all of them.
    expect(get.mock.calls.filter(([path]) => path === `${EARNED}?person=${PERSON}`)).toHaveLength(1);
  });

  it("says that earned tokens pay for phones as soon as the server says so, and counts none twice", async () => {
    // 70 of the 78 are in the balance now, 8 still wait.
    answers[BALANCE] = bought({ available: grid(170) });
    answers[EARNED] = earnings({ payable: sum(0, 0), in_balance: grid(70) });
    await open();
    expect(top()).toHaveAccessibleName("Wallet 178 GRID");
    const [first, second] = parts();
    expect(first).toBe("Bought100 GRID");
    expect(second).toMatch(/^Earned with your Mac78 GRIDThey pay for phones and builds, like bought ones\. 8 GRID of them wait a little first/);
    expect(screen.getByTestId("balance")).not.toHaveTextContent("yet");
    expect(screen.getByTestId("balance")).toHaveTextContent("Enough for 340 minutes");
    expect(screen.getByTestId("start")).toHaveTextContent("Enough for 340 minutes");
  });

  it("lets whoever is paid to his own wallet use what he earns instead", async () => {
    const wallet = { id: "w", address: "9xQeWvG816bUx9EPjHmaT23yvVM2ZWbrrpZb9PusVFin", set_at: "", usable_at: "", usable: true };
    answers[`${EARNED}/wallet`] = { network: "devnet", wallet };
    answers[EARNED] = earnings({ in_balance: "0", goes_to: "wallet" });
    await open();
    expect(parts()[1]).toContain("They do not pay for phones and builds.");
    expect(screen.getByTestId("start")).toHaveTextContent("100 GRID of them pay for phones and builds");
    const use = screen.getByRole("button", { name: "Use what I earn for phones and builds" });
    fireEvent.click(use);
    await passes(0);
    expect(screen.getByText("That did not work. Please try again.")).toBeVisible();

    put.mockResolvedValueOnce({ goes_to: "balance", wallet: true });
    answers[EARNED] = earnings({ in_balance: "0", goes_to: "balance" });
    fireEvent.click(use);
    await passes(0);
    await passes(0);
    expect(put).toHaveBeenLastCalledWith("/api/v1/provide/earnings/choice", { goes_to: "balance" });
    expect(parts()[1]).toContain("They pay for phones and builds, like bought ones.");
    expect(screen.queryByText("That did not work. Please try again.")).toBeNull();

    // And back.
    fireEvent.click(screen.getByRole("button", { name: "Pay out what I earn next to my own wallet" }));
    await passes(0);
    expect(put).toHaveBeenLastCalledWith("/api/v1/provide/earnings/choice", { goes_to: "wallet" });
  });

  it("has no sum while a part of it is missing, and says which", async () => {
    delete answers[EARNED];
    await open();
    expect(top()).toHaveAccessibleName("Wallet");
    expect(screen.queryByTestId("available")).toBeNull();
    expect(screen.getByTestId("balance")).toHaveTextContent("What you earned with a Mac cannot be read right now, so there is no sum here.");
    expect(screen.getByTestId("tokens")).toHaveTextContent("…");
    expect(parts()).toEqual([expect.stringMatching(/^In your balance100 GRID/), "Earned with your MacNot known right now"]);

    // Both answer, then the balance does not: what he has earned is still there.
    cleanup();
    answers[EARNED] = earnings();
    delete answers[BALANCE];
    await open();
    expect(top()).toHaveAccessibleName("Wallet");
    expect(screen.queryByTestId("available")).toBeNull();
    expect(screen.getByRole("alert")).toHaveTextContent("Your balance cannot be read right now. Your tokens are not lost.");
    expect(parts()).toEqual([expect.stringMatching(/^Earned with your Mac78 GRID/)]);
  });

  it("shows an old number only where it says that it is one", async () => {
    await open();
    delete answers[BALANCE];
    await passes(20_000);
    expect(screen.getByTestId("available")).toHaveTextContent("178 GRID");
    expect(screen.getByTestId("balance")).toHaveTextContent("These numbers are not the newest");
    expect(top()).toHaveAccessibleName("Wallet");
    expect(screen.getByTestId("start")).toHaveTextContent("Your balance cannot be read right now. Your tokens are not lost.");
    expect(screen.getByTestId("start")).not.toHaveTextContent("GRID");
    answers[BALANCE] = bought();
    await passes(20_000);
    expect(top()).toHaveAccessibleName("Wallet 178 GRID");
    expect(screen.getByTestId("tokens")).toHaveTextContent("178 GRID");
  });

  it.each([401, 403, 404])("keeps nothing of the last person when somebody else has signed in: %i", async (status) => {
    await open();
    // The balance is not for the new one, and his earnings do not come to a page that asks for those of another.
    answers[BALANCE] = new ApiError(status, "no", "");
    answers[EARNED] = new ApiError(403, "other_person", "");
    await passes(20_000);
    expect(top()).toHaveAccessibleName("Wallet");
    expect(screen.queryByTestId("available")).toBeNull();
    expect(document.body).not.toHaveTextContent(/178|78 GRID/);
    // A member of the same workspace may read its balance. That alone is no sum.
    answers[BALANCE] = bought();
    await passes(20_000);
    expect(top()).toHaveAccessibleName("Wallet");
    expect(screen.queryByTestId("available")).toBeNull();
    expect(parts()).toEqual([expect.stringMatching(/^In your balance100 GRID/), "Earned with your MacNot known right now"]);
  });

  it("does not keep that somebody never earned for the next one who signs in", async () => {
    answers[EARNED] = earnings({ earned: sum(0, 0), waiting: sum(0, 0), payable: sum(0, 0) });
    await open();
    expect(top()).toHaveAccessibleName("Wallet 100 GRID");
    answers[EARNED] = new ApiError(403, "other_person", "");
    await passes(20_000);
    expect(top()).toHaveAccessibleName("Wallet");
  });

  it.each([
    [999.9996, "999.999"],
    [1000, "1,000"],
    [1234.567, "1,234"],
    [-1.5, "−1.5"],
  ])("says %d at the narrow top as %s GRID, never more than there is", async (has, says) => {
    chosen = COMPANY;
    answers[BALANCE] = bought({ available: String(Math.round(has * 1e9)) });
    await open();
    expect(top()).toHaveAccessibleName(`Wallet ${says} GRID`);
  });

  it("does not take an answer for a sum that is none", async () => {
    for (const wrong of [{}, { ...earnings(), payable: undefined }, earnings({ in_balance: "much" }), { ...earnings(), earned: {} }]) {
      answers[EARNED] = wrong;
      await open();
      expect(top()).toHaveAccessibleName("Wallet");
      cleanup();
    }
  });

  it("speaks of no Mac to whoever never earned with one, also when that cannot be asked again", async () => {
    answers[EARNED] = earnings({ earned: sum(0, 0), waiting: sum(0, 0), payable: sum(0, 0) });
    await open();
    expect(top()).toHaveAccessibleName("Wallet 100 GRID");
    expect(parts()).toEqual(["Bought100 GRID"]);
    expect(screen.getByTestId("balance")).toHaveTextContent("Enough for 200 minutes");
    expect(get.mock.calls.some(([path]) => path.startsWith(`${EARNED}/builds`))).toBe(false);
    delete answers[EARNED];
    await passes(20_000);
    expect(top()).toHaveAccessibleName("Wallet 100 GRID");
  });

  it("speaks of nothing bought to whoever only earned, and names what was given", async () => {
    answers[BALANCE] = bought({ available: "0", lines: [] });
    await open();
    expect(top()).toHaveAccessibleName("Wallet 78 GRID");
    expect(parts()).toEqual([expect.stringMatching(/^Earned with your Mac78 GRID/)]);
    cleanup();
    const grant = { id: 1, at: "2026-12-26T10:00:00Z", kind: "grant", amount: grid(5) };
    answers[BALANCE] = bought({ available: grid(5), lines: [grant] });
    await open();
    expect(parts()[0]).toMatch(/^Given by ioGrid5 GRID/);
    cleanup();
    answers[BALANCE] = bought({ available: grid(105), lines: [...bought().lines, grant] });
    await open();
    expect(parts()[0]).toMatch(/^Bought and given105 GRID/);
  });

  it("says what has left for his own wallet and what is held back, and counts neither", async () => {
    answers[EARNED] = earnings({
      earned: sum(100, 9),
      waiting: sum(0, 0),
      payable: sum(0, 0),
      in_payout: sum(12),
      paid: sum(78),
      held: sum(10),
    });
    answers[`${EARNED}/wallet`] = {
      network: "devnet",
      wallet: { id: "7", address: "7cVfgArCheMR6Cs4t6vz5rfnqd56vZq4ndaBrY5xhcpb", set_at: "", usable_at: "", usable: true },
    };
    await open();
    expect(top()).toHaveAccessibleName("Wallet 100 GRID");
    const earned = screen.getAllByTestId("part")[1]!;
    expect(earned).toHaveTextContent(/^Earned with your Mac0 GRID/);
    expect(earned).toHaveTextContent("12 GRID more are on their way to your own wallet.");
    expect(earned).toHaveTextContent("78 GRID more have arrived in your own wallet, so they are not in the sum.");
    expect(earned).toHaveTextContent("10 GRID more are held back while an account is looked at. They are not in the sum.");
    expect(within(earned).getByRole("link", { name: "See each build and phone" })).toHaveAttribute("href", "/provider/earnings");
  });

  it("leaves what he earned out of the wallet of a company, and says where it is", async () => {
    chosen = COMPANY;
    await open();
    expect(top()).toHaveAccessibleName("Wallet 100 GRID");
    expect(top()).toHaveAttribute("href", `/customer/billing?workspace=${COMPANY}`);
    expect(parts()).toEqual(["Bought100 GRID"]);
    expect(screen.getByTestId("elsewhere")).toHaveTextContent("What you earned with your Mac is yours alone, so it is not in the wallet of this workspace.");
    expect(screen.getByRole("link", { name: "See your own wallet" })).toHaveAttribute("href", "/customer/billing");
    // Its members miss nothing when his earnings cannot be read.
    cleanup();
    delete answers[EARNED];
    await open();
    expect(top()).toHaveAccessibleName("Wallet 100 GRID");
    expect(screen.queryByTestId("elsewhere")).toBeNull();
  });

  it("has one history with both kinds, the newest first", async () => {
    answers[BALANCE] = bought({
      available: grid(100),
      lines: [
        { id: 3, at: "2026-12-26T12:58:00Z", kind: "earned", amount: grid(70) },
        { id: 2, at: "2026-12-26T12:51:00Z", kind: "topup", amount: grid(100) },
      ],
    });
    answers[EARNED] = earnings({
      payouts: [
        { id: "a", wallet: "7cVfgArCheMR6Cs4t6vz5rfnqd56vZq4ndaBrY5xhcpb", builds: 1, amount: grid(3), created_at: "2026-12-26T12:53:00Z", paid_at: "2026-12-26T12:54:00Z", signature: "sig" },
        { id: "b", wallet: "7cVfgArCheMR6Cs4t6vz5rfnqd56vZq4ndaBrY5xhcpb", builds: 1, amount: grid(4), created_at: "2026-12-26T12:52:30Z", returned_at: "2026-12-26T12:52:40Z" },
      ],
    });
    answers[`${EARNED}/builds`] = {
      builds: [
        build(1, "2026-12-26T12:59:00Z", 8, "waiting"),
        build(2, "2026-12-26T12:52:00Z", 1.7, "payable"),
        build(3, "2026-12-26T12:50:00Z", 5, "own"),
        build(4, "2026-12-26T12:40:00Z", 5, "refunded"),
      ],
      more: true,
    };
    await open();
    const rows = within(screen.getByTestId("history")).getAllByRole("listitem");
    expect(rows.map((r) => r.textContent!.replace(/\s/g, " "))).toEqual([
      expect.stringMatching(/^Earned with your Mac, 4 minutes.*Can be paid out from .*\+8 GRID$/),
      expect.stringMatching(/^Paid out to your own wallet that ends in hcpb.*See the transfer.*−3 GRID$/),
      expect.stringMatching(/^Earned with your Mac, 4 minutes.*Can be paid out\+1.7 GRID$/),
      expect.stringMatching(/^Tokens bought.*\+100 GRID$/),
    ]);
    expect(within(screen.getByTestId("history")).getByRole("link", { name: "Earnings" })).toHaveAttribute("href", "/provider/earnings");
    cleanup();

    delete answers[`${EARNED}/builds`];
    await open();
    expect(screen.getByTestId("history")).toHaveTextContent("What you earned with your Mac is missing here: it cannot be read right now.");
    expect(screen.getByTestId("history")).toHaveTextContent("Tokens bought");
  });
});

it("never more is earned than the balance has, so nothing bought is below zero while a phone runs", () => {
  const at = (available: string) =>
    sumOf({
      balance: { books: bought({ available }) as never, now: null, moved: "" },
      earnings: earnings({ waiting: sum(8), payable: sum(0, 0), in_balance: grid(102), goes_to: "balance" }),
      own: true,
    });
  expect(at(grid(89.2))).toMatchObject({ all: BigInt(grid(97.2)), bought: 0n, earned: BigInt(grid(97.2)) });
  expect(at(grid(102))).toMatchObject({ all: BigInt(grid(110)), bought: 0n, earned: BigInt(grid(110)) });
  expect(at(grid(110))).toMatchObject({ all: BigInt(grid(118)), bought: BigInt(grid(8)), earned: BigInt(grid(110)) });
  expect(at("0")).toMatchObject({ all: BigInt(grid(8)), bought: 0n, earned: BigInt(grid(8)) });
  expect(at(`-${grid(5)}`)).toMatchObject({ all: BigInt(grid(3)), bought: -BigInt(grid(5)), earned: BigInt(grid(8)) });
});

it("says of earned tokens that are stuck that they are not in the balance yet", async () => {
  answers[BALANCE] = bought({ available: grid(70) });
  answers[EARNED] = earnings({ waiting: sum(0, 0), payable: sum(8), in_balance: grid(70), goes_to: "balance" });
  answers[CREDIT] = counted(70, 0, { phone: 6_020 });
  await open();
  expect(parts()[1]).toContain("8 GRID of them are not in your balance yet.");
  cleanup();
  answers[EARNED] = earnings({ waiting: sum(0, 0), payable: sum(0, 0), in_balance: grid(70), goes_to: "balance" });
  await open();
  expect(parts()[1]).not.toContain("not in your balance yet");
});

it("a balance below nothing is part of the sum as it is", () => {
  const balance = { books: bought({ available: `-${grid(5)}` }) as never, now: null, moved: "" };
  expect(sumOf({ balance, earnings: earnings(), own: true })).toEqual({
    all: BigInt(grid(73)),
    bought: -BigInt(grid(5)),
    earned: BigInt(grid(78)),
    usable: false,
  });
});
