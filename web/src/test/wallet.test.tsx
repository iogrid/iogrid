/**
 * One wallet: what was bought and what was earned, one sum, at the top of each page and on the page Wallet.
 * It never says a sum of which a part is missing, and never tells an owner that his earned tokens pay for a
 * phone before the server does.
 */
import { act, cleanup, render, screen, within } from "@testing-library/react";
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
  vi.spyOn(api, "browserApi").mockReturnValue({ get } as unknown as ApiClient);
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.restoreAllMocks();
  get.mockClear();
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

describe("one wallet", () => {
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

it("a balance below nothing is part of the sum as it is", () => {
  const balance = { books: bought({ available: `-${grid(5)}` }) as never, now: null, moved: "" };
  expect(sumOf({ balance, earnings: earnings(), own: true })).toEqual({
    all: BigInt(grid(73)),
    bought: -BigInt(grid(5)),
    earned: BigInt(grid(78)),
    usable: false,
  });
});
