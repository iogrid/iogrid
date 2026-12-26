import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { EarningsView } from "@/app/provider/earnings/view";
import type { EarningBuild, OwnerEarnings } from "@/lib/types";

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
vi.mock("sonner", () => ({ toast: { error: vi.fn() } }));
// payout-wallet.test.tsx
vi.mock("@/app/provider/earnings/wallet", () => ({ PayoutWalletCard: () => null }));

const EARNINGS = "/api/v1/provide/earnings";
const BUILDS = "/api/v1/provide/earnings/builds";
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
    [BUILDS]: { builds: [build("build-new")], more: false },
  };
});

describe("EarningsView", () => {
  it("shows what is earned, waiting, payable and paid, each with its builds", async () => {
    render(<EarningsView />);
    await screen.findByText("15.3 GRID");
    expect(screen.getByText("15.3 GRID").parentElement).toHaveTextContent("9 builds");
    expect(screen.getByText("3.4 GRID").parentElement).toHaveTextContent(
      /2 builds and phones, the next from .*28.*\d{1,2}:\d{2}/,
    );
    expect(screen.getByText("5.1 GRID").parentElement).toHaveTextContent(
      "3 builds and phones, as soon as paying out opens",
    );
    expect(screen.getByText("6.8 GRID").parentElement).toHaveTextContent("4 builds");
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
    expect(container).toHaveTextContent(`Paid to your wallet about every ${words}, from 1 GRID on.`);
    expect(container).toHaveTextContent(/You earn 85 % .* without value\. What you order yourself/);
    expect(container).not.toHaveTextContent(/not open|as soon as/);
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
    expect((await screen.findByText("b1")).parentElement).toHaveTextContent(
      /4 minutes.*Can be paid out from .*21.*\d{1,2}:\d{2}/,
    );
    expect(screen.getByText("b2").parentElement).toHaveTextContent("Refunded to the customer");
    expect(screen.getByText("b3").parentElement).toHaveTextContent(
      /0 GRID1 minuteb3Your own build, earns nothing/,
    );
    expect(screen.getByText("b4").parentElement).toHaveTextContent("Held back");
    expect(screen.getByText("b5").parentElement).toHaveTextContent("Being checked");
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
    const line = async (id: string) => (await screen.findByText(id)).parentElement;
    expect(await line("p1")).toHaveTextContent(
      /612 \$GRID1440 minutesp1Still running\. 595 \$GRID paid so far$/,
    );
    expect(await line("p2")).toHaveTextContent(/p2Still running\. Can be paid out from /);
    expect(await line("p3")).toHaveTextContent(/p3Still running\. Nothing paid yet$/);
    expect(await line("p4")).toHaveTextContent(/p4595 \$GRID paid so far$/);
    expect(await line("p5")).toHaveTextContent(/p5Still running\. Paid, transaction 5sig$/);
    // Several transfers paid it: each stands under Payouts.
    expect(await line("p6")).toHaveTextContent(/p6Paid$/);
  });

  it("goes on when a phone that runs has moved to the top meanwhile", async () => {
    answers[BUILDS] = { builds: [build("b1"), build("phone", { running: true })], more: true };
    answers[`${BUILDS}?before=phone`] = {
      builds: [build("b1"), build("b2", { minutes: 7 })],
      more: true,
    };
    answers[`${BUILDS}?before=b2`] = { builds: [build("b3")], more: false };
    render(<EarningsView />);
    fireEvent.click(await screen.findByRole("button", { name: "Show older builds" }));
    expect(await screen.findByText("b2")).toBeInTheDocument();
    expect(screen.getAllByText("b1")).toHaveLength(1);
    fireEvent.click(screen.getByRole("button", { name: "Show older builds" }));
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
    fireEvent.click(await screen.findByRole("button", { name: "Show older builds" }));
    expect(await screen.findByText("b3")).toBeInTheDocument();
    expect(screen.getByText("b1")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Show older builds" })).toBeNull();

    fireEvent.click(screen.getByRole("tab", { name: "Paid" }));
    expect(await screen.findByText("Nothing here.")).toBeInTheDocument();
    expect(screen.queryByText("b1")).toBeNull();
    expect(asked.at(-1)).toBe(`${BUILDS}?state=paid`);
  });

  it("tells an owner whose payouts are stopped", async () => {
    earnings.stopped = true;
    earnings.held = sum(3, 5.1);
    earnings.payable = sum(0, 0);
    render(<EarningsView />);
    expect(await screen.findByRole("alert")).toHaveTextContent("Payouts to you are stopped");
    expect(screen.getByText("5.1 GRID").parentElement).toHaveTextContent("3 builds");
  });

  it("shows a dash and not a zero when the server does not answer", async () => {
    answers = { "/api/v1/provide/dashboard": { has_provider: true } };
    const { container } = render(<EarningsView />);
    expect(await screen.findByText("The server did not answer.")).toBeInTheDocument();
    expect(screen.getAllByText("—")).toHaveLength(4);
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
