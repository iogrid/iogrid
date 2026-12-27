import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { Earned } from "@/components/balance/earned";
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
vi.mock("@/components/balance/earned-wallet", () => ({
  EarnedWallet: ({ mine }: { mine: OwnerWallet | null }) => <p data-testid="my-wallet">{mine?.wallet?.address ?? "none"}</p>,
}));

const DASHBOARD = "/api/v1/provide/dashboard";
const EARNINGS = "/api/v1/provide/earnings";
const BUILDS = "/api/v1/provide/earnings/builds";
const WALLET = "/api/v1/provide/earnings/wallet";
const PAYOUT = "7f0c1d52-0b0e-4a37-8f7b-2f2f3f1f9a01";
const HIS = "9xQeWvG816bUx9EPjHmaT23yvVM2ZWbrrpZb9PusVFin";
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

const soon = (minutes: number) => new Date(Date.now() + minutes * 60_000).toISOString();
const wallet = (usable: boolean): OwnerWallet => ({
  network: "devnet",
  wallet: { id: "1", address: "9xQe", set_at: soon(-5), usable_at: soon(usable ? -1 : 5), usable },
});

let earnings: OwnerEarnings;

afterEach(() => vi.useRealTimers());

beforeEach(() => {
  vi.setSystemTime(new Date(2026, 11, 27, 12)); // the page says "Today" for the day itself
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
    [DASHBOARD]: { has_provider: true },
    [EARNINGS]: earnings,
    [WALLET]: wallet(true),
    [BUILDS]: { builds: [build("build-new")], more: false },
  };
});

const TIME = String.raw`\d{1,2}:\d{2}( [AP]M)?`;
/** The line of a build or a phone, by its whole number. */
const line = (id: string) => screen.getByTitle(id).closest("li");
/** The line that says how much is in one place. */
const place = (name: string) =>
  within(screen.getByRole("list", { name: "Where it is now" })).getByText(name).closest("li");
const head = () => screen.getByTestId("earned");
const come = (n = 9) => screen.findByText(new RegExp(`earned so far, by ${n}`));

describe("What my computers earned", () => {
  it("shows one large number, and where each part of it is now", async () => {
    render(<Earned />);
    await come();
    expect(head()).toHaveTextContent("15.3GRID earned so far, by 9 orders");
    expect(place("It waits a little")).toHaveTextContent(
      new RegExp(`2 orders. In case somebody gets their money back. The next is ready .*28.* at ${TIME}.*3.4 GRID$`),
    );
    expect(place("Not in your wallet yet")).toHaveTextContent(/As soon as paying out opens\..*5\.1 GRID$/);
    expect(place("Came into your wallet")).toHaveTextContent(/4 orders\..*6\.8 GRID$/);
    // Where nothing is, no line stands.
    for (const none of ["On its way to your wallet", "Came into your balance", "Held back"]) {
      expect(head()).not.toHaveTextContent(none);
    }
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.queryByText("What was sent to your wallet")).toBeNull();
  });

  it("says the share, that it is test money, and that paying out is not open yet", async () => {
    render(<Earned />);
    await come();
    expect(head()).toHaveTextContent(
      "You get 85 % of what is paid for the work of your computer. What you order yourself earns nothing there. It is kept for you here: paying out is not open yet. Test money: it pays here, and is not real money yet.",
    );
  });

  it.each([
    [600, "10 minutes"],
    [3600, "hour"],
    [86400, "24 hours"],
    [5400, "90 minutes"],
  ])("says when and from which amount on it comes, as the service has it: %d s", async (every, words) => {
    earnings.paying_out = { from: "1000000000", every_seconds: every };
    render(<Earned />);
    await come();
    expect(head()).toHaveTextContent(
      `It comes to your wallet by itself, about every ${words}, as soon as there is 1 GRID or more.`,
    );
    expect(head()).not.toHaveTextContent(/not open|opens/);
  });

  it.each([
    [{ network: "devnet", wallet: null }, "5", "Connect a wallet below. Then it comes to you by itself, about every 10 minutes", "As soon as you have a wallet."],
    [wallet(false), "5", new RegExp(`Your new wallet is used from Today, ${TIME} on, and nothing is sent before\\. Then about every 10 minutes`), new RegExp(`From Today, ${TIME} on, to your new wallet\\.`)],
    [wallet(true), "5", "It comes to your wallet by itself, about every 10 minutes", "It comes by itself."],
    [wallet(true), "0.4", "It comes to your wallet by itself", "Less than 1 GRID: it comes with what you earn next."],
  ])("says what his wallet means for it", async (mine, payable, above, below) => {
    vi.useFakeTimers({ now: new Date(2026, 11, 20, 12), toFake: ["Date"] });
    try {
      answers[WALLET] = mine?.wallet ? { ...mine, wallet: { ...mine.wallet, usable_at: soon(mine.wallet.usable ? -1 : 5) } } : mine;
      earnings.paying_out = { from: "1000000000", every_seconds: 600 };
      earnings.payable = sum(1, Number(payable));
      render(<Earned />);
      await come();
      expect(head()).toHaveTextContent(above);
      expect(place("Not in your wallet yet")).toHaveTextContent(below);
    } finally {
      vi.useRealTimers();
    }
  });

  it("shows what came into his balance, and says that the rest comes there too", async () => {
    earnings.goes_to = "balance";
    earnings.credited = sum(4, 104);
    earnings.paying_out = { from: "1000000000", every_seconds: 600 };
    answers[WALLET] = { network: "devnet", wallet: null };
    render(<Earned />);
    await come();
    expect(place("Came into your balance")).toHaveTextContent("104 GRID");
    expect(head()).toHaveTextContent("It comes into your balance by itself, after a while.");
    expect(place("Not in your balance yet")).toHaveTextContent(
      "It comes by itself. If that takes more than an hour, we are looking at the Mac it comes from.",
    );
    expect(head()).not.toHaveTextContent(/Connect a wallet|As soon as you have a wallet|kept for you/);
  });

  it("says nothing about paying out while it does not know", async () => {
    delete answers[EARNINGS];
    render(<Earned />);
    await screen.findByTitle("build-new");
    expect(head()).toHaveTextContent("What your computers earned does not answer right now.");
    expect(head()).not.toHaveTextContent(/not open|You get/);
  });

  it("names the state of every build", async () => {
    answers[BUILDS] = {
      builds: [
        build("b1", { state: "waiting" }),
        build("b2", { state: "refunded", amount: "0" }),
        build("b3", { state: "own", amount: "0", minutes: 1 }),
        build("b4", { state: "held" }),
        build("b5", { state: "unknown" }),
        build("b6", { state: "credited", credited: "1700000000" }),
      ],
      more: false,
    };
    render(<Earned />);
    await screen.findByTitle("b1");
    expect(line("b1")).toHaveTextContent(new RegExp(`4 minutes.*Ready on .*21.* at ${TIME}\\.`));
    expect(line("b2")).toHaveTextContent("The money went back.");
    expect(line("b3")).toHaveTextContent(/one minute.*Your own order, it earns nothing\. Number b30 GRID$/);
    expect(line("b4")).toHaveTextContent("Held back while an account is looked at.");
    expect(line("b5")).toHaveTextContent("Being checked.");
    expect(line("b6")).toHaveTextContent("In your balance.");
  });

  it("says when each ran, for how long, what was paid for it and what is his", async () => {
    const local = (h: number, m: number) => new Date(2026, 11, 20, h, m).toISOString();
    const nine = { from: local(6, 22), to: local(6, 31), minutes: 9, charged: "4500000000", amount: "3825000000" };
    answers[BUILDS] = {
      builds: [
        build("b1", { ...nine, phone: true }),
        build("b2", { ...nine, phone: false, state: "refunded" }),
        build("b3", { ...nine, state: "own", amount: "0" }),
        build("b4", { minutes: 9, closed_at: local(6, 31) }), // a service from before the new fields
        build("b5", { ...nine, from: new Date(2026, 11, 19, 23, 50).toISOString() }),
        build("b6", { ...nine, phone: false, program: true }),
        build("b7", { ...nine, phone: false, ai: true, minutes: 0 }),
      ],
      more: false,
    };
    render(<Earned />);
    await screen.findByTitle("b1");
    expect(line("b1")).toHaveTextContent(/^A phone, 9 minutes/);
    expect(line("b1")).toHaveTextContent(/, 0?6:22( AM)? to 0?6:31( AM)?\. 85 % of 4\.5 GRID at 0\.5 GRID each\..*3\.83 GRID$/);
    expect(line("b2")).toHaveTextContent(/^A build, 9 minutes.*\. 4\.5 GRID went back to who paid it\..* Number b20 GRID$/);
    expect(line("b3")).toHaveTextContent(/^A build or phone, 9 minutes.*\. You paid 4\.5 GRID yourself\..* Number b30 GRID$/);
    expect(line("b4")).toHaveTextContent(/, 0?6:22( AM)? to 0?6:31( AM)? .*1\.7 GRID$/);
    expect(line("b5")).toHaveTextContent(/, 11:50( PM)? to .*, 0?6:31|, 23:50 to .*, 0?6:31/);
    expect(line("b6")).toHaveTextContent(/^A program, 9 minutes/);
    expect(line("b7")).toHaveTextContent(/^AI models.*\. 85 % of 4\.5 GRID\..*3\.83 GRID$/);
  });

  it("says of an order of which parts are in several places how much is where", async () => {
    const parts = (more: object) =>
      build("x", { state: "several", amount: "3825000000", in_payout: "0", payable: "0", waiting: "0", ...more });
    answers[BUILDS] = {
      builds: [
        { ...parts({ payable: "2125000000", waiting: "1700000000", waits_until: new Date().toISOString() }), build_id: "p1" },
        { ...parts({ paid: "2125000000", waiting: "1700000000", waits_until: new Date().toISOString() }), build_id: "p2" },
        { ...parts({ paid: "850000000", in_payout: "1275000000", payable: "1700000000" }), build_id: "p3" },
        { ...parts({ paid: "850000000" }), build_id: "p4" },
        { ...parts({ paid: "850000000", credited: "1275000000", waiting: "1700000000" }), build_id: "p5" },
      ],
      more: false,
    };
    render(<Earned />);
    await screen.findByTitle("p1");
    expect(line("p1")).toHaveTextContent(new RegExp(`2\\.13 GRID ready, 1\\.7 GRID ready at ${TIME}\\.`));
    expect(line("p2")).toHaveTextContent(new RegExp(`2\\.13 GRID in your wallet, 1\\.7 GRID ready at ${TIME}\\.`));
    expect(line("p3")).toHaveTextContent("0.85 GRID in your wallet, 1.28 GRID on its way, 1.7 GRID ready.");
    expect(line("p4")).toHaveTextContent("0.85 GRID in your wallet, 2.98 GRID held back.");
    expect(line("p5")).toHaveTextContent("0.85 GRID in your wallet, 1.28 GRID in your balance, 1.7 GRID waiting a little.");
  });

  it("shows a phone that runs as one line that says how much of it is paid", async () => {
    const phone = { phone: true, minutes: 1440, amount: "612000000000" };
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
    render(<Earned />);
    await screen.findByTitle("p1");
    expect(line("p1")).toHaveTextContent(/^A phone, 1,440 minutes.*Still running\. 595 GRID in your wallet so far\..*612 GRID$/);
    expect(line("p2")).toHaveTextContent(/Still running\. Ready /);
    expect(line("p3")).toHaveTextContent("Still running. Nothing is in your wallet yet.");
    expect(line("p4")).toHaveTextContent("595 GRID in your wallet so far.");
    expect(line("p4")).not.toHaveTextContent("Still running");
    expect(line("p5")).toHaveTextContent(/Still running\. In your wallet\..*See the transfer/);
    // Several transfers paid it: each stands in the list of what was sent.
    expect(line("p6")).toHaveTextContent(/In your wallet\. Number p6612 GRID$/);
  });

  it("goes on when a phone that runs has moved to the top meanwhile", async () => {
    answers[BUILDS] = { builds: [build("b1"), build("phone", { running: true })], more: true };
    answers[`${BUILDS}?before=phone`] = { builds: [build("b1"), build("b2", { minutes: 7 })], more: true };
    answers[`${BUILDS}?before=b2`] = { builds: [build("b3")], more: false };
    render(<Earned />);
    fireEvent.click(await screen.findByRole("button", { name: "Show older ones" }));
    expect(await screen.findByTitle("b2")).toBeInTheDocument();
    expect(screen.getAllByTitle("b1")).toHaveLength(1);
    fireEvent.click(await screen.findByRole("button", { name: "Show older ones" }));
    expect(await screen.findByTitle("b3")).toBeInTheDocument();
    expect(screen.getAllByTitle("phone")).toHaveLength(1);
  });

  it("shows what was sent to his wallet, and the builds in it", async () => {
    earnings.payouts = [
      {
        id: PAYOUT,
        wallet: HIS,
        builds: 4,
        amount: "6800000000",
        created_at: "2026-12-22T10:00:00Z",
        paid_at: "2026-12-22T10:01:00Z",
        signature: "5sig/natureOfTheTransfer",
      },
      {
        id: "7f0c1d52-0b0e-4a37-8f7b-2f2f3f1f9a02",
        wallet: HIS,
        builds: 1,
        amount: "11000000000",
        created_at: "2026-12-21T10:00:00Z",
        returned_at: "2026-12-21T10:01:00Z",
        return_reason: "the wallet cannot take it",
      },
    ];
    answers[`${BUILDS}?payout=${PAYOUT}`] = { builds: [build("in-the-payout", { state: "paid" })], more: false };
    const { container } = render(<Earned />);
    expect(await screen.findByRole("link", { name: /^See the transfer ?\(opens in a new tab\)$/ })).toHaveAttribute(
      "href",
      "https://explorer.solana.com/tx/5sig%2FnatureOfTheTransfer?cluster=devnet",
    );
    expect(container).toHaveTextContent("In the wallet that ends in VFin.");
    expect(container).toHaveTextContent("It did not arrive: the wallet cannot take it. It is sent once more.");
    expect(container).toHaveTextContent("Your wallet may not list this test money by its name yet.");
    fireEvent.click(screen.getByRole("button", { name: "4 orders" }));
    expect(await screen.findByTitle("in-the-payout")).toBeInTheDocument();
    expect(screen.queryByTitle("build-new")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Of one transfer", pressed: true }));
    expect(await screen.findByTitle("build-new")).toBeInTheDocument();
  });

  it("goes on after the last build shown, and begins again with another state", async () => {
    answers[BUILDS] = { builds: [build("b1"), build("b2")], more: true };
    answers[`${BUILDS}?before=b2`] = { builds: [build("b3")], more: false };
    answers[`${BUILDS}?state=paid`] = { builds: [], more: false };
    render(<Earned />);
    fireEvent.click(await screen.findByRole("button", { name: "Show older ones" }));
    expect(await screen.findByTitle("b3")).toBeInTheDocument();
    expect(screen.getByTitle("b1")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Show older ones" })).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "In your wallet" }));
    expect(await screen.findByText("Nothing here.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "In your wallet", pressed: true })).toBeVisible();
    expect(screen.queryByTitle("b1")).toBeNull();
    expect(asked.at(-1)).toBe(`${BUILDS}?state=paid`);
  });

  it("says of a transfer on its way that it is, and has no link to it yet", async () => {
    earnings.payouts = [{ id: PAYOUT, wallet: HIS, builds: 1, amount: "1700000000", created_at: soon(-1) }];
    const { container } = render(<Earned />);
    expect((await screen.findByRole("list", { name: "What was sent to your wallet" }))).toHaveTextContent(
      new RegExp(`${TIME}: 1\\.7 GRID.*On its way to the wallet that ends in VFin\\.`),
    );
    expect(container).not.toHaveTextContent(/See the transfer|may not list/);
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
      render(<Earned />);
      fireEvent.click(await screen.findByRole("button", { name: "Show older ones" }));
      await screen.findByTitle("b3");

      answers[EARNINGS] = { ...earnings, earned: sum(10, 17) };
      answers[BUILDS] = { builds: [build("b0"), build("b1", { state: "in_payout" })], more: true };
      answers[`${BUILDS}?before=b1`] = { builds: [build("b2"), build("b3")], more: false };
      asked.length = 0;
      await wait(30_000);
      expect(head()).toHaveTextContent("17GRID earned so far, by 10");
      expect(line("b1")).toHaveTextContent("On its way to your wallet.");
      for (const id of ["b0", "b2", "b3"]) expect(line(id)).toBeVisible();
      expect(asked.sort()).toEqual([DASHBOARD, DASHBOARD, EARNINGS, BUILDS, `${BUILDS}?before=b1`, WALLET]);

      // No answer for once: what is known stays.
      answers = {};
      await wait(30_000);
      expect(head()).toHaveTextContent("17GRID earned so far, by 10");
      expect(line("b1")).toBeVisible();
      expect(screen.getByText("This list does not answer right now. We ask again by ourselves.")).toBeVisible();
    });

    it("says what runs now within 15 seconds, and stops when nobody knows it any more", async () => {
      render(<Earned />);
      await come();
      expect(screen.queryByText(/^Running now/)).toBeNull();
      const phone = { build_id: "p", provider_id: "m1", phone: true, minutes: 3, charged: "1500000000", own: false };
      answers[DASHBOARD] = { has_provider: true, running: [phone] };
      await wait(15_000);
      expect(screen.getByText(/^Running now: 3 minutes, .* GRID so far\. It is booked every few minutes\.$/)).toBeVisible();
      delete answers[DASHBOARD];
      await wait(15_000);
      expect(screen.queryByText(/^Running now/)).toBeNull();
      expect(head()).toHaveTextContent("15.3GRID earned so far");
    });

    it("rests while nobody looks at it, and asks at once when somebody does", async () => {
      render(<Earned />);
      await come();
      hidden.mockReturnValue(true);
      asked.length = 0;
      await wait(120_000);
      expect(asked).toEqual([]);

      answers[EARNINGS] = { ...earnings, earned: sum(10, 17) };
      hidden.mockReturnValue(false);
      fireEvent(document, new Event("visibilitychange"));
      fireEvent.focus(window);
      expect(await come(10)).toBeVisible();
      expect(asked.filter((path) => path === EARNINGS)).toHaveLength(1);
    });
  });

  it("tells an owner whose payouts are stopped", async () => {
    earnings.stopped = true;
    earnings.paying_out = { from: "1000000000", every_seconds: 600 };
    earnings.held = sum(3, 5.1);
    earnings.payable = sum(1, 2);
    render(<Earned />);
    expect(await screen.findByRole("alert")).toHaveTextContent("Payouts to you are stopped while we look at your account.");
    expect(place("Held back")).toHaveTextContent("5.1 GRID");
    expect(head()).not.toHaveTextContent("by itself");
    expect(place("Not in your wallet yet")).toHaveTextContent("Not while your payouts are stopped.");
  });

  it("shows a dash and not a zero when the server does not answer", async () => {
    answers = { [DASHBOARD]: { has_provider: true } };
    const { container } = render(<Earned />);
    expect(await screen.findByText(/^What your computers earned does not answer right now\. Nothing of it is lost/)).toBeVisible();
    expect(await screen.findByText(/^This list does not answer right now/)).toBeVisible();
    expect(head()).toHaveTextContent(/^–/);
    expect(container).not.toHaveTextContent(/\d GRID|Nothing here/);
  });

  it("keeps the earnings of an owner who has no Mac any more", async () => {
    answers[DASHBOARD] = { has_provider: false };
    render(<Earned />);
    expect(await come()).toBeVisible();
  });

  it("invites who has no Mac and no earnings to connect one", async () => {
    answers[DASHBOARD] = { has_provider: false };
    earnings.earned = sum(0, 0);
    render(<Earned />);
    expect(await screen.findByText("None of your computers is connected, so nothing is earned here yet.")).toBeVisible();
    expect(screen.getByRole("link", { name: "Add a computer" })).toHaveAttribute("href", "/macs/new");
    expect(screen.queryByText("Order by order")).toBeNull();
  });

  it("shows his wallet also without a Mac and without earnings", async () => {
    answers[DASHBOARD] = { has_provider: false };
    earnings.earned = sum(0, 0);
    render(<Earned />);
    expect(await screen.findByRole("link", { name: "Add a computer" })).toBeVisible();
    await waitFor(() => expect(screen.getByTestId("my-wallet")).toHaveTextContent("9xQe"));
    cleanup();

    delete answers[EARNINGS]; // and when what he earned does not answer
    render(<Earned />);
    expect(await screen.findByRole("link", { name: "Add a computer" })).toBeVisible();
    await waitFor(() => expect(screen.getByTestId("my-wallet")).toHaveTextContent("9xQe"));
  });
});
