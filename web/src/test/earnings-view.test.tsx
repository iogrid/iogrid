import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { EarningsView } from "@/app/provider/earnings/view";
import type { EarningBuild, OwnerEarnings, OwnerWallet } from "@/lib/types";

/** The answer per path; none means that the server does not answer. */
let answers: Record<string, unknown>;
const asked: string[] = [];

vi.mock("@/lib/api", () => ({
  browserApi: () => ({
    get: async (url: string) => {
      asked.push(url);
      const answer = answers[url] ?? answers[url.split("?")[0]];
      if (!answer) throw new Error("no answer");
      return answer;
    },
  }),
}));
// payout-wallet.test.tsx
vi.mock("@/app/provider/earnings/wallet", () => ({ PayoutWalletCard: () => null }));

const DASHBOARD = "/api/v1/provide/dashboard";
const EARNINGS = "/api/v1/provide/earnings";
const BUILDS = "/api/v1/provide/earnings/builds";
const WALLET = "/api/v1/provide/earnings/wallet";
const PAYOUT = "7f0c1d52-0b0e-4a37-8f7b-2f2f3f1f9a01";
const sum = (builds: number, grid: number) => ({ builds, amount: String(grid * 1_000_000_000) });
const build = (id: string, more: Partial<EarningBuild> = {}): EarningBuild => ({
  build_id: id,
  provider_id: "11111111-1111-4111-8111-111111111111",
  minutes: 4,
  amount: "1700000000",
  paid: "0",
  state: "payable",
  running: false,
  closed_at: "2026-12-20T10:00:00Z",
  payable_from: "2026-12-21T10:00:00Z",
  ...more,
});

/** In so many minutes: the page says the time alone when that is today. */
const soon = (minutes: number) => new Date(Date.now() + minutes * 60_000).toISOString();
const wallet = (usable: boolean): OwnerWallet => ({
  network: "devnet",
  wallet: { id: "1", address: "9xQe", set_at: soon(-5), usable_at: soon(usable ? -1 : 5), usable },
});
const tile = (label: string) =>
  screen.getByRole("heading", { name: label }).parentElement!.parentElement!;

let earnings: OwnerEarnings;

beforeEach(() => {
  asked.length = 0;
  earnings = {
    network: "devnet",
    share: 85,
    earned: sum(9, 15.3),
    held: sum(0, 0),
    waiting: sum(2, 3.4),
    payable: sum(3, 5.1),
    in_payout: sum(0, 0),
    paid: sum(4, 6.8),
    next_payable_at: "2026-12-28T10:00:00Z",
    stopped: false,
    payouts: [],
  };
  answers = {
    "/api/v1/provide/dashboard": { has_provider: true },
    [EARNINGS]: earnings,
    [WALLET]: wallet(true),
    [BUILDS]: { builds: [build("build-new")], more: false },
  };
});

const line = (id: string) => screen.getByText(id).closest("li");

describe("EarningsView", () => {
  it("shows where each part of his earnings is, and says once how many orders there are", async () => {
    const { container } = render(<EarningsView />);
    await screen.findByText("15.3 GRID");
    expect(tile("Earned")).toHaveTextContent("15.3 GRID9 builds and phones");
    expect(tile("Waiting")).toHaveTextContent(
      /3\.4 GRIDKept for a while, in case the customer gets his money back\. The next is free at .*28.*\d{1,2}:\d{2}/,
    );
    expect(tile("Can be paid out")).toHaveTextContent("5.1 GRIDAs soon as paying out opens.");
    expect(tile("On its way")).toHaveTextContent("0 GRID");
    expect(tile("Paid")).toHaveTextContent("6.8 GRID");
    // One that is paid part by part is in several of them.
    expect(container.textContent!.match(/\d+ builds? (and|or) phones?/g)).toEqual(["9 builds and phones"]);
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.queryByText("Payouts")).toBeNull();
  });

  it("says the share, that it has no value, and that paying out is not open yet", async () => {
    const { container } = render(<EarningsView />);
    await screen.findByText("15.3 GRID");
    expect(container).toHaveTextContent("Paying out is not open yet.");
    expect(container).toHaveTextContent(/You earn 85 % .* without value\. It is kept for you here\./);
    expect(container).toHaveTextContent("What you order yourself earns nothing on your own Mac.");
  });

  it.each([
    [600, "10 minutes"],
    [3600, "hour"],
    [86400, "24 hours"],
    [5400, "90 minutes"],
  ])("says when and from which amount on it is paid, as the service has it: %d s", async (every, words) => {
    earnings.paying_out = { from: "1000000000", every_seconds: every };
    const { container } = render(<EarningsView />);
    await screen.findByText("15.3 GRID");
    expect(container).toHaveTextContent(
      `Paid to your wallet automatically, about every ${words}, as soon as there is 1 GRID or more.`,
    );
    expect(container).toHaveTextContent(/You earn 85 % .* without value\. What you order yourself/);
    expect(container).not.toHaveTextContent(/not open|As soon as/);
  });

  it.each([
    [{ network: "devnet", wallet: null }, "5", /^Connect a wallet below\. Then you are paid automatically, about every 10 minutes/, "As soon as you have a wallet."],
    [wallet(false), "5", /^Nothing is paid before .*\d{1,2}:\d{2}.*, when your new wallet is used\. Then about every 10 minutes/, /^From .*\d{1,2}:\d{2}.* on, to your new wallet\.$/],
    [wallet(true), "5", /^Paid to your wallet automatically/, "It goes to your wallet by itself."],
    [wallet(true), "0.4", /^Paid to your wallet automatically/, "Less than 1 GRID: it is paid with what you earn next."],
  ])("says what his wallet means for the payout", async (mine, payable, above, below) => {
    answers[WALLET] = mine;
    earnings.paying_out = { from: "1000000000", every_seconds: 600 };
    earnings.payable = sum(1, Number(payable));
    render(<EarningsView />);
    expect(await screen.findByText(above)).toBeVisible();
    expect(screen.getByText(below)).toBeVisible();
  });

  it("shows what went into his balance, and says that the rest goes there too", async () => {
    earnings.goes_to = "balance";
    earnings.credited = sum(4, 104);
    earnings.paying_out = { from: "1000000000", every_seconds: 600 };
    answers[WALLET] = { network: "devnet", wallet: null };
    const { container } = render(<EarningsView />);
    expect(await screen.findByText("104 GRID")).toBeVisible();
    expect(screen.getByRole("heading", { name: "In your balance" })).toBeVisible();
    expect(container).toHaveTextContent("What you earn goes into your balance by itself, after a while.");
    expect(container).toHaveTextContent("If it stays here for more than an hour, we are looking at the Mac it comes from.");
    expect(container).not.toHaveTextContent(/Connect a wallet below|As soon as you have a wallet|kept for you here/);
  });

  it("shows no balance of earnings while the server knows none", async () => {
    render(<EarningsView />);
    await screen.findByText("15.3 GRID");
    expect(screen.queryByRole("heading", { name: "In your balance" })).toBeNull();
  });

  it("says nothing about paying out while it does not know", async () => {
    delete answers[EARNINGS];
    const { container } = render(<EarningsView />);
    await screen.findByText("build-new");
    expect(container).toHaveTextContent("You earn a share");
    expect(container).not.toHaveTextContent("not open");
  });

  it("names the state of every build", async () => {
    answers[BUILDS] = {
      builds: [
        build("b1", { state: "waiting" }),
        build("b2", { state: "refunded", amount: "0" }),
        build("b3", { state: "own", amount: "0", minutes: 1 }),
        build("b4", { state: "held" }),
        build("b5", { state: "unknown" }),
      ],
      more: false,
    };
    render(<EarningsView />);
    await screen.findByText("b1");
    expect(line("b1")).toHaveTextContent(/4 minutes.*Can be paid out from .*21.*\d{1,2}:\d{2}/);
    expect(line("b2")).toHaveTextContent("Refunded to the customer");
    expect(line("b3")).toHaveTextContent(/1 minute0 GRIDYour own order, earns nothingb3$/);
    expect(line("b4")).toHaveTextContent("Held back");
    expect(line("b5")).toHaveTextContent("Being checked");
  });

  it("says when each ran, for how long, what the customer paid and what is his", async () => {
    const local = (h: number, m: number) => new Date(2026, 11, 20, h, m).toISOString();
    const nine = { from: local(6, 22), to: local(6, 31), minutes: 9, charged: "4500000000", amount: "3825000000" };
    answers[BUILDS] = {
      builds: [
        build("b1", nine),
        build("b2", { ...nine, state: "refunded" }),
        build("b3", { ...nine, state: "own", amount: "0" }),
        build("b4", { minutes: 9, closed_at: local(6, 31) }), // a billing-svc from before the new fields
        build("b5", { ...nine, from: new Date(2026, 11, 19, 23, 50).toISOString() }),
      ],
      more: false,
    };
    render(<EarningsView />);
    await screen.findByText("b1");
    expect(line("b1")).toHaveTextContent(
      /^Dec 20.* 0?6:22.* to 0?6:31.*9 minutes at 0\.5 GRID each3\.825 GRID85 % of the 4\.5 GRID that the customer paid/,
    );
    expect(line("b2")).toHaveTextContent(/0 GRIDThe customer got 4\.5 GRID back/);
    expect(line("b3")).toHaveTextContent(/0 GRIDYou paid 4\.5 GRID yourself/);
    expect(line("b4")).toHaveTextContent(/^Dec 20.* 0?6:22.* to 0?6:31.*9 minutes1\.7 GRID/);
    expect(line("b5")).toHaveTextContent(/^Dec 19.* 11:50.* to Dec 20.* 0?6:31/);
  });

  it("says of an order in good standing what can be paid out and from when on the rest", async () => {
    const parts = (more: object) =>
      build("x", { state: "several", amount: "3825000000", in_payout: "0", payable: "0", waiting: "0", ...more });
    answers[BUILDS] = {
      builds: [
        { ...parts({ payable: "2125000000", waiting: "1700000000", waits_until: new Date().toISOString() }), build_id: "p1" },
        { ...parts({ paid: "2125000000", waiting: "1700000000", waits_until: new Date().toISOString() }), build_id: "p2" },
        { ...parts({ paid: "850000000", in_payout: "1275000000", payable: "1700000000" }), build_id: "p3" },
        { ...parts({ paid: "850000000" }), build_id: "p4" },
        { ...parts({ paid: "850000000", credited: "1275000000", waiting: "1700000000" }), build_id: "p5" },
        { ...parts({ credited: "1275000000" }), build_id: "p6" },
        { ...parts({ state: "credited", credited: "3825000000" }), build_id: "p7" },
      ],
      more: false,
    };
    const { container } = render(<EarningsView />);
    await screen.findByText("p1");
    expect(line("p1")).toHaveTextContent(/2\.125 GRID can be paid out, 1\.7 GRID from \d{1,2}:\d{2}( [AP]M)?p1$/);
    expect(line("p2")).toHaveTextContent(/2\.125 GRID paid, 1\.7 GRID can be paid out from \d{1,2}:\d{2}( [AP]M)?p2$/);
    expect(line("p3")).toHaveTextContent(/0\.85 GRID paid, 1\.275 GRID on its way, 1\.7 GRID can be paid outp3$/);
    expect(line("p4")).toHaveTextContent(/0\.85 GRID paid, 2\.975 GRID held backp4$/);
    expect(line("p5")).toHaveTextContent(/0\.85 GRID paid, 1\.275 GRID in your balance, 1\.7 GRID can be paid outp5$/);
    expect(line("p6")).toHaveTextContent(/1\.275 GRID in your balance, 2\.55 GRID held backp6$/);
    expect(line("p7")).toHaveTextContent(/In your balancep7$/);
    expect(container).not.toHaveTextContent("Being checked");
  });

  it("shows a phone that runs as one line that says how much of it is paid", async () => {
    const phone = { minutes: 1440, amount: "612000000000" };
    answers[BUILDS] = {
      builds: [
        build("p1", { ...phone, running: true, state: "several", paid: "595000000000" }),
        build("p2", { ...phone, running: true, state: "waiting" }),
        build("p3", { ...phone, running: true, state: "several" }),
        build("p4", { ...phone, state: "several", paid: "595000000000" }),
        build("p5", { ...phone, running: true, state: "paid", signature: "5sig" }),
        build("p6", { ...phone, state: "paid", paid: "612000000000" }),
      ],
      more: false,
    };
    render(<EarningsView />);
    await screen.findByText("p1");
    expect(line("p1")).toHaveTextContent(/1440 minutes612 GRIDStill running\. 595 GRID paid so farp1$/);
    expect(line("p2")).toHaveTextContent(/Still running\. Can be paid out from /);
    expect(line("p3")).toHaveTextContent(/Still running\. Nothing paid yetp3$/);
    expect(line("p4")).toHaveTextContent(/GRID595 GRID paid so farp4$/);
    expect(line("p5")).toHaveTextContent(/Still running\. Paid, transaction 5sigp5$/);
    // Several transfers paid it: each stands under Payouts.
    expect(line("p6")).toHaveTextContent(/GRIDPaidp6$/);
  });

  it("goes on when a phone that runs has moved to the top meanwhile", async () => {
    answers[BUILDS] = { builds: [build("b1"), build("phone", { running: true })], more: true };
    answers[`${BUILDS}?before=phone`] = {
      builds: [build("b1"), build("b2", { minutes: 7 })],
      more: true,
    };
    answers[`${BUILDS}?before=b2`] = { builds: [build("b3")], more: false };
    render(<EarningsView />);
    fireEvent.click(await screen.findByRole("button", { name: "Show older ones" }));
    expect(await screen.findByText("b2")).toBeInTheDocument();
    expect(screen.getAllByText("b1")).toHaveLength(1);
    fireEvent.click(screen.getByRole("button", { name: "Show older ones" }));
    expect(await screen.findByText("b3")).toBeInTheDocument();
    expect(screen.getAllByText("phone")).toHaveLength(1);
  });

  it("shows a payout with its transaction, and the builds in it", async () => {
    earnings.payouts = [
      {
        id: PAYOUT,
        wallet: "9xQeWvG816bUx9EPjHmaT23yvVM2ZWbrrpZb9PusVFin",
        builds: 4,
        amount: "6800000000",
        created_at: "2026-12-22T10:00:00Z",
        paid_at: "2026-12-22T10:01:00Z",
        signature: "5sig/natureOfTheTransfer",
      },
      {
        id: "7f0c1d52-0b0e-4a37-8f7b-2f2f3f1f9a02",
        wallet: "9xQeWvG816bUx9EPjHmaT23yvVM2ZWbrrpZb9PusVFin",
        builds: 1,
        amount: "11000000000",
        created_at: "2026-12-21T10:00:00Z",
        returned_at: "2026-12-21T10:01:00Z",
        return_reason: "the wallet cannot take it",
      },
    ];
    answers[`${BUILDS}?payout=${PAYOUT}`] = {
      builds: [build("in-the-payout", { state: "paid" })],
      more: false,
    };
    const { container } = render(<EarningsView />);
    expect(await screen.findByRole("link", { name: /transaction/ })).toHaveAttribute(
      "href",
      "https://explorer.solana.com/tx/5sig%2FnatureOfTheTransfer?cluster=devnet",
    );
    expect(container).toHaveTextContent("Your wallet app may not list this test token yet.");
    expect(container).toHaveTextContent(
      "Not sent: the wallet cannot take it. It can be paid out again.",
    );
    fireEvent.click(screen.getByRole("button", { name: "4 builds and phones" }));
    expect(await screen.findByText("in-the-payout")).toBeInTheDocument();
    expect(screen.queryByText("build-new")).toBeNull();
  });

  it("goes on after the last build shown, and begins again with another state", async () => {
    answers[BUILDS] = { builds: [build("b1"), build("b2")], more: true };
    answers[`${BUILDS}?before=b2`] = { builds: [build("b3")], more: false };
    answers[`${BUILDS}?state=paid`] = { builds: [], more: false };
    render(<EarningsView />);
    fireEvent.click(await screen.findByRole("button", { name: "Show older ones" }));
    expect(await screen.findByText("b3")).toBeInTheDocument();
    expect(screen.getByText("b1")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Show older ones" })).toBeNull();

    fireEvent.click(screen.getByRole("tab", { name: "Paid" }));
    expect(await screen.findByText("Nothing here.")).toBeInTheDocument();
    expect(screen.queryByText("b1")).toBeNull();
    expect(asked.at(-1)).toBe(`${BUILDS}?state=paid`);
  });

  it("says nothing of a link to the explorer while there is none", async () => {
    earnings.payouts = [
      { id: PAYOUT, wallet: "9xQeWvG816bUx9EPjHmaT23yvVM2ZWbrrpZb9PusVFin", builds: 1, amount: "1700000000", created_at: soon(-1) },
    ];
    const { container } = render(<EarningsView />);
    expect((await screen.findByRole("heading", { name: "Payouts" })).parentElement).toHaveTextContent(
      /\d{1,2}:\d{2}.*1\.7 GRID.*On its way/,
    );
    expect(container).not.toHaveTextContent("The link shows");
  });

  describe("while it stays open", () => {
    const hidden = vi.spyOn(document, "hidden", "get");
    beforeEach(() => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      hidden.mockReturnValue(false);
    });
    afterEach(() => vi.useRealTimers());
    const wait = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));

    it("asks again every half minute, also for what he had opened, and forgets nothing", async () => {
      answers[BUILDS] = { builds: [build("b1"), build("b2")], more: true };
      answers[`${BUILDS}?before=b2`] = { builds: [build("b3")], more: false };
      render(<EarningsView />);
      fireEvent.click(await screen.findByRole("button", { name: "Show older ones" }));
      await screen.findByText("b3");

      answers[EARNINGS] = { ...earnings, earned: sum(10, 17) };
      answers[WALLET] = wallet(true);
      answers[BUILDS] = { builds: [build("b0"), build("b1", { state: "in_payout" })], more: true };
      answers[`${BUILDS}?before=b1`] = { builds: [build("b2"), build("b3")], more: false };
      asked.length = 0;
      await wait(30_000);
      expect(screen.getByText("17 GRID")).toBeVisible();
      expect(line("b1")).toHaveTextContent("On its way");
      for (const id of ["b0", "b2", "b3"]) expect(line(id)).toBeVisible();
      expect(asked.sort()).toEqual([DASHBOARD, DASHBOARD, EARNINGS, BUILDS, `${BUILDS}?before=b1`, WALLET]);

      // No answer for once: what is known stays.
      answers = {};
      await wait(30_000);
      expect(screen.getByText("17 GRID")).toBeVisible();
      expect(line("b1")).toBeVisible();
      expect(screen.getByRole("status")).toHaveTextContent("This page asks again by itself.");
    });

    it("says what runs now within 15 seconds, and stops when nobody knows it any more", async () => {
      render(<EarningsView />);
      await screen.findByText("15.3 GRID");
      expect(screen.queryByText(/^Running now/)).toBeNull();
      const phone = { build_id: "p", provider_id: "m1", phone: true, minutes: 3, charged: "1500000000", own: false };
      answers[DASHBOARD] = { has_provider: true, running: [phone] };
      await wait(15_000);
      expect(screen.getByText("Running now: 3 minutes, 1.275 GRID so far. It is booked every few minutes.")).toBeVisible();
      delete answers[DASHBOARD];
      await wait(15_000);
      expect(screen.queryByText(/^Running now/)).toBeNull();
      expect(screen.getByText("15.3 GRID")).toBeVisible();
    });

    it("rests while nobody looks at it, and asks at once when somebody does", async () => {
      render(<EarningsView />);
      await screen.findByText("15.3 GRID");
      hidden.mockReturnValue(true);
      asked.length = 0;
      await wait(120_000);
      expect(asked).toEqual([]);

      answers[EARNINGS] = { ...earnings, earned: sum(10, 17) };
      hidden.mockReturnValue(false);
      fireEvent(document, new Event("visibilitychange"));
      fireEvent.focus(window);
      expect(await screen.findByText("17 GRID")).toBeVisible();
      expect(asked.filter((path) => path === EARNINGS)).toHaveLength(1);
    });
  });

  it("tells an owner whose payouts are stopped", async () => {
    earnings.stopped = true;
    earnings.held = sum(3, 5.1);
    earnings.payable = sum(0, 0);
    render(<EarningsView />);
    expect(await screen.findByRole("alert")).toHaveTextContent("Payouts to you are stopped");
    expect(tile("Held back")).toHaveTextContent("5.1 GRID");
    expect(screen.queryByText(/^Paid to your wallet/)).toBeNull();
  });

  it("shows a dash and not a zero when the server does not answer", async () => {
    answers = { "/api/v1/provide/dashboard": { has_provider: true } };
    const { container } = render(<EarningsView />);
    expect(await screen.findByRole("status")).toHaveTextContent("The server did not answer.");
    expect(screen.getAllByText("—")).toHaveLength(5);
    expect(container).not.toHaveTextContent(/\d GRID/);
  });

  it("keeps the earnings of an owner who has no machine any more", async () => {
    answers["/api/v1/provide/dashboard"] = { has_provider: false };
    render(<EarningsView />);
    expect(await screen.findByText("15.3 GRID")).toBeInTheDocument();
  });

  it("invites who has no machine and no earnings to pair one", async () => {
    answers["/api/v1/provide/dashboard"] = { has_provider: false };
    earnings.earned = sum(0, 0);
    render(<EarningsView />);
    await waitFor(() =>
      expect(screen.getByText(/have not added a machine/)).toBeInTheDocument(),
    );
    expect(screen.queryByText("Builds and phones")).toBeNull();
  });
});
