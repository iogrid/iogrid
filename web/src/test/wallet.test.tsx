/**
 * One balance: what was bought and what was earned, one sum, in the bar of each page and on its own page.
 * It never says a sum of which a part is missing, and never tells an owner that his earned tokens pay for a
 * phone before the server does.
 */
import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Balance } from "@/components/balance/balance";
import { SendPage } from "@/components/balance/send";
import { Frame } from "@/components/layout/frame";
import * as api from "@/lib/api";
import { ApiError, type ApiClient } from "@/lib/api";
import type { OwnerEarnings } from "@/lib/types";
import { MOMENT } from "@/lib/use-settled";
import { sumOf, WalletProvider } from "@/lib/wallet";
import { withHome } from "./home-answer";

const HIS = "22222222-2222-4222-8222-222222222222";
const COMPANY = "33333333-3333-4333-8333-333333333333";
const PERSON = "11111111-1111-4111-8111-111111111111";
let chosen = HIS;
vi.mock("@/lib/use-workspace", () => ({
  useWorkspace: () => ({ id: chosen, error: null, person: PERSON, all: [{ id: HIS, name: "his", own: true }, { id: COMPANY, name: "a company" }] }),
  useWorkspaceLink: () => (href: string) => (chosen === HIS ? href : `${href}?workspace=${chosen}`),
}));
vi.mock("next/navigation", () => ({
  useSearchParams: () => new URLSearchParams(),
  usePathname: () => "/balance",
  useRouter: () => ({ replace: vi.fn() }),
}));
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

const no = new ApiError(503, "unavailable", "");
let answers: Record<string, unknown>;
const get = vi.fn(async (path: string) => {
  const answer = answers[path.split("?")[0]!];
  if (answer === undefined) throw no;
  if (answer instanceof Error) throw answer;
  return answer;
});
const put = vi.fn();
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
  vi.spyOn(api, "browserApi").mockReturnValue({ get: withHome(get), put } as unknown as ApiClient);
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.restoreAllMocks();
  get.mockClear();
  put.mockReset();
});

const passes = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));
/** As the frame has it: the bar, and the page. */
async function open() {
  const page = render(
    <Frame me="Sam">
      <Balance />
    </Frame>,
  );
  await passes(0);
  await passes(0);
  return page;
}
const top = () => screen.getByTestId("bar-balance");
const NONE = /^–$/;
/** The page above its history, as one line of text. */
const says = () => screen.getByTestId("balance").textContent!.replace(/\s+/g, " ");
/** The number that he may use, and what it is made of. */
const parts = () => says().match(/^([\d.,−–]+)(.*?)(?:$|Test money|Your|Buy|Send|Use)/)?.[0];
const history = () => within(screen.getByTestId("history"));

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
const SHOP = "/api/v1/customer/billing/topups";
const shop = (more: object = {}) => ({
  sells: true,
  broken: false,
  test: true,
  label: "ioGrid balance 2222-2222",
  unit: grid(1),
  unit_price: 8,
  currency: "USD",
  unit_minutes: 2,
  min_units: 10,
  max_units: 1000,
  topups: [],
  ...more,
});

describe("one balance", () => {
  /** The ways on, in the order in which they stand. */
  const ways = () =>
    within(screen.getByTestId("balance"))
      .queryAllByRole("link")
      .map((a) => [a.textContent, a.getAttribute("href")]);

  it("leads to a month of the VPN where one is sold to whoever looks", async () => {
    answers[SHOP] = { ...shop(), vpn_month: "60000000000" };
    await open();
    expect(ways()).toContainEqual(["A month of the VPN", "/balance/vpn"]);
  });

  it("leads to buying and to sending, and nowhere that is closed", async () => {
    answers[SHOP] = shop();
    await open();
    expect(ways()).toEqual([
      ["Buy GRID", "/balance/buy"],
      ["Send", "/balance/send"],
    ]);
    expect(says()).toContain("14.24 dollars. Test money: it pays here, and is not real money yet.");
    cleanup();
    // Nothing is sold, and no wallet can be connected.
    answers[SHOP] = shop({ sells: false });
    answers[`${EARNED}/wallet`] = { network: "devnet", wallet: null };
    await open();
    expect(ways()).toEqual([]);
    cleanup();
    // The page to buy says itself what is wrong with the payments.
    answers[SHOP] = shop({ sells: false, broken: true });
    await open();
    expect(ways()).toEqual([["Buy GRID", "/balance/buy"]]);
  });

  it("offers whoever only earns what he can do with it", async () => {
    answers[SHOP] = shop();
    answers[BALANCE] = bought({ available: grid(70), lines: [{ id: 1, at: "2026-12-26T12:51:00Z", kind: "earned", amount: grid(70) }] });
    answers[EARNED] = earnings({ payable: sum(0, 0), in_balance: grid(70) });
    await open();
    expect(screen.getByTestId("available")).toHaveTextContent(/^70$/);
    expect(says()).not.toMatch(/bought/);
    expect(ways()).toEqual([
      ["Send to my wallet", "/balance/send"],
      ["Use them for a phone", `/phones?workspace=${HIS}`],
      ["Buy GRID", "/balance/buy"],
    ]);
    cleanup();
    // His phone is open and needs more in a few minutes: that comes first.
    answers[BALANCE] = bought({ available: grid(1), reserved: grid(4), lines: [{ id: 1, at: "2026-12-26T12:51:00Z", kind: "earned", amount: grid(5) }] });
    answers[EARNED] = earnings({ payable: sum(0, 0), in_balance: grid(5) });
    answers[CREDIT] = counted(5, 1, { open: 10, phone: 2 });
    await open();
    expect(screen.getByTestId("low")).toBeInTheDocument();
    expect(ways()).toEqual([
      ["Buy GRID", "/balance/buy"],
      ["Send", "/balance/send"],
    ]);
  });

  it("warns by the minutes that the service counts", async () => {
    // 5 GRID are ten minutes of a first price, and 500 of a low one.
    answers[BALANCE] = bought({ available: "0", reserved: grid(5) });
    answers[CREDIT] = counted(5, 5, { open: 500, phone: 10 });
    await open();
    expect(screen.queryByTestId("low")).toBeNull();
    cleanup();
    answers[CREDIT] = counted(5, 5, { open: 12, phone: 10 });
    await open();
    expect(screen.getByTestId("low")).toHaveTextContent("Your GRID are enough for 12 minutes more. A phone is paused when they are used up");
    cleanup();
    answers[CREDIT] = counted(5, 5, { open: 0, phone: 0 });
    await open();
    expect(screen.getByTestId("low")).toHaveTextContent("Your GRID are nearly used up.");
  });

  it("puts days of saved data into one line, but not across what happened between them", async () => {
    const day = (id: number, at: string) => ({ id, at, kind: "storage", amount: `-${grid(0.1)}`, phone: true, gb: 1 });
    answers[BALANCE] = bought({
      lines: [
        day(9, "2026-12-26T06:00:00Z"),
        day(8, "2026-12-25T06:00:00Z"),
        { id: 7, at: "2026-12-24T12:00:00Z", kind: "close", amount: `-${grid(2)}`, minutes: 4, phone: true },
        day(6, "2026-12-24T06:00:00Z"),
        day(5, "2026-12-23T06:00:00Z"),
        { id: 4, at: "2026-12-21T12:00:00Z", kind: "earned", amount: grid(8) },
        day(3, "2026-12-21T06:00:00Z"),
      ],
    });
    await open();
    const rows = history().getAllByRole("listitem").map((r) => r.textContent!.replace(/\s/g, " "));
    expect(rows).toEqual([
      expect.stringMatching(/A phoneKept for 2 days\..*−0\.2$/),
      expect.stringMatching(/A phoneOpen for 4 minutes\..*−2$/),
      expect.stringMatching(/A phoneKept for 2 days\..*−0\.2$/),
      expect.stringMatching(/^Your Mac.*\+8/),
      expect.stringMatching(/A phoneKept for a day, 1 GB\..*−0\.1$/),
    ]);
  });

  it("shows what he has bought and earned as one sum, everywhere the same", async () => {
    await open();
    expect(top()).toHaveTextContent(/^178$/);
    expect(top().closest("a")).toHaveAttribute("href", "/balance");
    expect(top().closest("a")).toHaveAccessibleName("178 his, in GRID, see what came in and went out");
    expect(screen.getByTestId("available")).toHaveTextContent(/^178$/);
    // An older server: the 78 are counted, and are not said to be of use already.
    expect(parts()).toMatch(/^178GRID=100bought, still here\+78earned by your computers, and not here yet/);
    expect(says()).not.toContain("yours to use");
    // One reading for all of them.
    expect(get.mock.calls.filter(([path]) => path === `${EARNED}?person=${PERSON}`)).toHaveLength(1);
  });

  it("says that earned GRID are there to use as soon as the server says so, and counts none twice", async () => {
    // 70 of the 78 are in the balance now, 8 still wait.
    answers[BALANCE] = bought({ available: grid(170) });
    answers[EARNED] = earnings({ payable: sum(0, 0), in_balance: grid(70) });
    await open();
    expect(top()).toHaveTextContent(/^170$/);
    expect(parts()).toMatch(/^170GRID, yours to use=100bought, still here\+70earned by your computers, still here/);
    expect(screen.getByTestId("coming")).toHaveTextContent(
      "+8 on its way from your computers. It waits a little first, in case somebody gets their money back.",
    );
  });

  it("lets whoever is paid to his own wallet use what he earns instead", async () => {
    const wallet = { id: "w", address: "9xQeWvG816bUx9EPjHmaT23yvVM2ZWbrrpZb9PusVFin", set_at: "", usable_at: "", usable: true };
    answers[`${EARNED}/wallet`] = { network: "devnet", wallet };
    answers[EARNED] = earnings({ in_balance: "0", goes_to: "wallet" });
    await open();
    expect(top()).toHaveTextContent(/^100$/);
    expect(screen.getByTestId("coming")).toHaveTextContent("+8 on its way from your computers to your wallet.");
    expect(screen.getByTestId("late")).toHaveTextContent("+70 not in your wallet yet.");
    const card = within(screen.getByTestId("goes-to-wallet"));
    expect(card.getByRole("heading")).toHaveTextContent("What your Mac earns goes to your wallet.");
    put.mockRejectedValueOnce(no);
    const keep = card.getByRole("button", { name: "Keep it here" });
    fireEvent.click(keep);
    await passes(0);
    expect(card.getByRole("alert")).toHaveTextContent("That did not work, and nothing has changed. Try again in a moment.");

    put.mockResolvedValueOnce({ goes_to: "balance", wallet: true });
    answers[EARNED] = earnings({ in_balance: "0", goes_to: "balance" });
    fireEvent.click(keep);
    await passes(0);
    await passes(0);
    expect(put).toHaveBeenLastCalledWith("/api/v1/provide/earnings/choice", { goes_to: "balance" });
    expect(screen.queryByTestId("goes-to-wallet")).toBeNull();
    expect(screen.getByTestId("coming")).toHaveTextContent("+8 on its way from your computers. It waits");
    expect(screen.getByTestId("late")).toHaveTextContent("+70 not in your balance yet. It comes by itself; if that takes more than an hour");
  });

  it("lets him change where it goes before he has earned anything", async () => {
    const wallet = { id: "w", address: "9xQeWvG816bUx9EPjHmaT23yvVM2ZWbrrpZb9PusVFin", set_at: "", usable_at: "", usable: true };
    const nothing = { earned: sum(0, 0), waiting: sum(0, 0), payable: sum(0, 0), in_balance: "0" };
    answers[`${EARNED}/wallet`] = { network: "devnet", wallet };
    answers["/api/v1/customer/billing/sends"] = { offered: true, least: grid(1), most: grid(100), waits: "0", today: grid(5000) };
    const open = async (goes_to: "balance" | "wallet") => {
      answers[EARNED] = earnings({ ...nothing, goes_to });
      const page = render(
        <WalletProvider>
          <SendPage person={PERSON} />
        </WalletProvider>,
      );
      await passes(0);
      await passes(0);
      return page;
    };
    const { unmount } = await open("wallet");
    expect(within(screen.getByTestId("always")).getByRole("button", { name: "Keep it here" })).toBeVisible();
    unmount();
    await open("balance"); // nothing earned and nothing to turn back
    expect(screen.queryByTestId("always")).toBeNull();
  });

  it("sends what he earns to his wallet by itself when he wants that", async () => {
    const wallet = { id: "w", address: "9xQeWvG816bUx9EPjHmaT23yvVM2ZWbrrpZb9PusVFin", set_at: "", usable_at: "", usable: true };
    answers[`${EARNED}/wallet`] = { network: "devnet", wallet, connects_ping: true };
    answers["/api/v1/customer/billing/sends"] = { offered: true, least: grid(1), most: grid(100), waits: "0", today: grid(5000) };
    answers[EARNED] = earnings({ in_balance: "0", goes_to: "balance" });
    render(
      <WalletProvider>
        <SendPage person={PERSON} />
      </WalletProvider>,
    );
    await passes(0);
    await passes(0);
    const card = within(screen.getByTestId("always"));
    expect(card.getByRole("heading")).toHaveTextContent("What your Mac earns stays here.");
    put.mockRejectedValueOnce(no);
    fireEvent.click(card.getByRole("button", { name: "Always send it to my wallet" }));
    await passes(0);
    expect(card.getByRole("status")).toHaveTextContent("That did not work, and nothing has changed.");

    put.mockResolvedValueOnce({ goes_to: "wallet", wallet: true });
    answers[EARNED] = earnings({ in_balance: "0", goes_to: "wallet" });
    fireEvent.click(card.getByRole("button", { name: "Always send it to my wallet" }));
    await passes(0);
    await passes(0);
    expect(put).toHaveBeenLastCalledWith("/api/v1/provide/earnings/choice", { goes_to: "wallet" });
    expect(card.getByRole("status")).toHaveTextContent("Done. It holds from now on.");
    expect(card.getByRole("heading")).toHaveTextContent("What your Mac earns goes to your wallet by itself.");
    expect(card.getByRole("button")).toHaveTextContent("Keep it here");
    const times = put.mock.calls.length;
    fireEvent.click(card.getByRole("button")); // the second press of a double one does not turn it back
    await passes(0);
    expect(put).toHaveBeenCalledTimes(times);
    put.mockResolvedValueOnce({ goes_to: "balance", wallet: true });
    await passes(MOMENT);
    fireEvent.click(card.getByRole("button"));
    await passes(0);
    expect(put).toHaveBeenCalledTimes(times + 1);
  });

  it("has no sum while a part of it is missing, and says which", async () => {
    delete answers[EARNED];
    await open();
    expect(top()).toHaveTextContent(NONE);
    expect(screen.queryByTestId("available")).toBeNull();
    expect(screen.getByRole("alert")).toHaveTextContent(
      "What you earned does not answer right now, so there is no sum. Nothing of it is lost, and we ask again.",
    );
    // What came and went is there all the same.
    expect(history().getByText("Bought")).toBeInTheDocument();

    // Both answer, then the balance does not: what he has earned is still there.
    cleanup();
    answers[EARNED] = earnings();
    delete answers[BALANCE];
    await open();
    expect(top()).toHaveTextContent(NONE);
    expect(screen.queryByTestId("available")).toBeNull();
    expect(screen.getByRole("alert")).toHaveTextContent("Your balance does not answer right now. Your GRID are safe, and we ask again.");
    expect(screen.getByTestId("coming")).toHaveTextContent("+8 on its way");
  });

  it("shows an old number only where it says that it is one", async () => {
    await open();
    delete answers[BALANCE];
    await passes(20_000);
    expect(screen.getByTestId("available")).toHaveTextContent(/^178$/);
    expect(says()).toMatch(/This was so at \d\d:\d\d.*\. We cannot reach ioGrid right now, and try again\./);
    expect(top()).toHaveTextContent(/^178$/);
    expect(top().closest("a")).toHaveTextContent(/at \d\d:\d\d/);
    answers[BALANCE] = bought();
    await passes(20_000);
    expect(top()).toHaveTextContent(/^178$/);
    expect(top().closest("a")).toHaveTextContent(/his$/);
    expect(says()).not.toContain("This was so");
  });

  it.each([401, 403, 404])("keeps nothing of the last person when somebody else has signed in: %i", async (status) => {
    await open();
    // The balance is not for the new one, and his earnings do not come to a page that asks for those of another.
    answers[BALANCE] = new ApiError(status, "no", "");
    answers[EARNED] = new ApiError(403, "other_person", "");
    await passes(20_000);
    expect(top()).toHaveTextContent(NONE);
    expect(screen.queryByTestId("available")).toBeNull();
    expect(screen.getByTestId("balance")).not.toHaveTextContent(/178|78|\+8/);
    // A member of the same workspace may read its balance. That alone is no sum.
    answers[BALANCE] = bought();
    await passes(20_000);
    expect(top()).toHaveTextContent(NONE);
    expect(screen.queryByTestId("available")).toBeNull();
    expect(screen.getByRole("alert")).toHaveTextContent("What you earned does not answer right now");
  });

  it("does not keep that somebody never earned for the next one who signs in", async () => {
    answers[EARNED] = earnings({ earned: sum(0, 0), waiting: sum(0, 0), payable: sum(0, 0) });
    await open();
    expect(top()).toHaveTextContent(/^100$/);
    answers[EARNED] = new ApiError(403, "other_person", "");
    await passes(20_000);
    expect(top()).toHaveTextContent(NONE);
  });

  it.each([
    [999.9996, "999.99"],
    [1000, "1,000"],
    [1234.567, "1,234.56"],
    [-1.5, "−1.5"],
  ])("says %d in the bar as %s GRID, never more than there is", async (has, text) => {
    chosen = COMPANY;
    answers[BALANCE] = bought({ available: String(Math.round(has * 1e9)) });
    await open();
    expect(top().textContent).toBe(text);
  });

  it("does not take an answer for a sum that is none", async () => {
    for (const wrong of [{}, { ...earnings(), payable: undefined }, earnings({ in_balance: "much" }), { ...earnings(), earned: {} }]) {
      answers[EARNED] = wrong;
      await open();
      expect(top()).toHaveTextContent(NONE);
      cleanup();
    }
  });

  it("speaks of no Mac to whoever never earned with one, also when that cannot be asked again", async () => {
    answers[EARNED] = earnings({ earned: sum(0, 0), waiting: sum(0, 0), payable: sum(0, 0) });
    await open();
    expect(top()).toHaveTextContent(/^100$/);
    expect(screen.getByTestId("available")).toHaveTextContent(/^100$/);
    expect(says()).toContain("GRID, yours to use");
    expect(says()).not.toMatch(/Mac|bought/);
    expect(get.mock.calls.some(([path]) => path.startsWith(`${EARNED}/builds`))).toBe(false);
    delete answers[EARNED];
    await passes(20_000);
    expect(top()).toHaveTextContent(/^100$/);
  });

  it("speaks of nothing bought to whoever only earned, and names what was given", async () => {
    answers[BALANCE] = bought({ available: "0", lines: [] });
    await open();
    expect(top()).toHaveTextContent(/^78$/);
    expect(says()).not.toMatch(/bought/);
    cleanup();
    const grant = { id: 1, at: "2026-12-26T10:00:00Z", kind: "grant", amount: grid(5) };
    answers[BALANCE] = bought({ available: grid(105), lines: [...bought().lines, grant] });
    await open();
    expect(parts()).toMatch(/^183GRID=105bought or given, still here\+78earned by your computers/);
    expect(history().getByText("A present")).toBeInTheDocument();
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
    expect(top()).toHaveTextContent(/^100$/);
    expect(says()).toContain("12 on the way to your wallet right now.");
    expect(says()).toContain("10 GRID are held back while an account is looked at. They are not in the number.");
    expect(history().getByRole("link", { name: "What my computers earned" })).toHaveAttribute("href", "/balance/earned");
    expect(history().getByRole("link", { name: "My wallet" })).toHaveAttribute("href", "/balance/earned#wallet");
  });

  it("leaves what he earned out of the balance of a company, and says where it is", async () => {
    chosen = COMPANY;
    await open();
    expect(top()).toHaveTextContent(/^100$/);
    expect(top().closest("a")).toHaveAttribute("href", `/balance?workspace=${COMPANY}`);
    expect(screen.getByTestId("available")).toHaveTextContent(/^100$/);
    expect(says()).toContain("GRID, for all of a company");
    expect(screen.queryByTestId("coming")).toBeNull();
    expect(screen.getByTestId("elsewhere")).toHaveTextContent("What your computers earned is yours alone, so it is not in this number.");
    expect(screen.getByRole("link", { name: "See your own balance" })).toHaveAttribute("href", `/balance?workspace=${HIS}`);
    const balances = within(screen.getByRole("navigation", { name: "Balances" }));
    expect(balances.getByRole("link", { name: "My own" })).toHaveAttribute("href", `/balance?workspace=${HIS}`);
    expect(balances.getByRole("link", { name: "a company" })).toHaveAttribute("aria-current", "true");
    // Its members miss nothing when his earnings cannot be read.
    cleanup();
    delete answers[EARNED];
    await open();
    expect(top()).toHaveTextContent(/^100$/);
    expect(screen.queryByTestId("elsewhere")).toBeNull();
  });

  it("has one history of all that came and went, and beside it what never was in the balance", async () => {
    answers[BALANCE] = bought({
      available: grid(170),
      lines: [
        { id: 3, at: "2026-12-26T12:58:00Z", kind: "earned", amount: grid(70), builds: 2, phones: 1 },
        { id: 2, at: "2026-12-26T12:51:00Z", kind: "topup", amount: grid(100), topup: "t1" },
      ],
    });
    answers[EARNED] = earnings({
      payable: sum(0, 0),
      in_balance: grid(70),
      payouts: [
        { id: "a", wallet: "7cVfgArCheMR6Cs4t6vz5rfnqd56vZq4ndaBrY5xhcpb", builds: 1, amount: grid(3), created_at: "2026-12-26T12:53:00Z", paid_at: "2026-12-26T12:54:00Z", signature: "sig" },
        { id: "b", wallet: "7cVfgArCheMR6Cs4t6vz5rfnqd56vZq4ndaBrY5xhcpb", builds: 1, amount: grid(4), created_at: "2026-12-26T12:52:30Z", returned_at: "2026-12-26T12:52:40Z" },
      ],
    });
    await open();
    const rows = history().getAllByRole("listitem");
    expect(rows.map((r) => r.textContent!.replace(/\s/g, " "))).toEqual([
      expect.stringMatching(/^Your MacWorked for 2 apps and one phone\..*\+70/),
      expect.stringMatching(/^BoughtPaid with Ping\..*\+100/),
    ]);
    // The shop does not know that order, so nothing leads to a receipt that is not there.
    expect(within(rows[1]!).queryByRole("link")).toBeNull();
    const straight = screen.getByTestId("payouts");
    expect(straight).toHaveTextContent("In the wallet that ends in hcpb");
    expect(straight).toHaveTextContent("It came back. It is sent once more.");
    expect(within(straight).getAllByRole("link", { name: /See the transfer/, hidden: true })).toHaveLength(1);
  });
});

it("never more is earned than the balance has, so nothing bought is below zero while a phone runs", () => {
  const at = (available: string) =>
    sumOf({
      balance: { books: bought({ available }) as never, now: null, moved: "" },
      earnings: earnings({ waiting: sum(8), payable: sum(0, 0), in_balance: grid(102), goes_to: "balance" }),
      own: true,
    });
  const coming = BigInt(grid(8));
  expect(at(grid(89.2))).toMatchObject({ all: BigInt(grid(89.2)), coming, bought: 0n, earned: BigInt(grid(89.2)) });
  expect(at(grid(102))).toMatchObject({ all: BigInt(grid(102)), coming, bought: 0n, earned: BigInt(grid(102)) });
  expect(at(grid(110))).toMatchObject({ all: BigInt(grid(110)), coming, bought: BigInt(grid(8)), earned: BigInt(grid(102)) });
  expect(at("0")).toMatchObject({ all: 0n, coming, bought: 0n, earned: 0n });
  expect(at(`-${grid(5)}`)).toMatchObject({ all: -BigInt(grid(5)), coming, bought: -BigInt(grid(5)), earned: 0n });
});

it("says of earned tokens that are stuck that they are not in the balance yet, and not that they wait for a customer", async () => {
  answers[BALANCE] = bought({ available: grid(70) });
  answers[EARNED] = earnings({ waiting: sum(0, 0), payable: sum(8), in_balance: grid(70), goes_to: "balance" });
  await open();
  expect(screen.getByTestId("late")).toHaveTextContent(
    "+8 not in your balance yet. It comes by itself; if that takes more than an hour, we are looking at the Mac it comes from.",
  );
  expect(screen.queryByTestId("coming")).toBeNull();
  cleanup();
  answers[EARNED] = earnings({ waiting: sum(8), payable: sum(0, 0), in_balance: grid(70), goes_to: "balance" });
  await open();
  expect(screen.getByTestId("coming")).toHaveTextContent(
    "+8 on its way from your computers. It waits a little first, in case somebody gets their money back.",
  );
  expect(screen.queryByTestId("late")).toBeNull();
});

it("a balance below nothing is part of the sum as it is", () => {
  const balance = { books: bought({ available: `-${grid(5)}` }) as never, now: null, moved: "" };
  expect(sumOf({ balance, earnings: earnings(), own: true })).toEqual({
    all: BigInt(grid(73)),
    bought: -BigInt(grid(5)),
    earned: BigInt(grid(78)),
    coming: 0n,
    usable: false,
  });
});
