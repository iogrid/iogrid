/**
 * Buying GRID on /balance/buy, and what /balance says of an order. What the person sees comes from our own service alone,
 * on every load of the page, and never from the address he comes back to.
 */
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Balance as Page } from "@/components/balance/balance";
import { Buy } from "@/components/balance/buy";
import { ReceiptPage } from "@/components/balance/receipt";
import * as api from "@/lib/api";
import { ApiError, type ApiClient } from "@/lib/api";
import { WalletProvider } from "@/lib/wallet";
import { whenOf } from "@/components/balance/words";
import { withHome } from "./home-answer";

const WORKSPACE = "22222222-2222-4222-8222-222222222222";
const OWN = "44444444-4444-4444-8444-444444444444";
let chosen: string | null = WORKSPACE;
let address = "";
vi.mock("@/lib/use-workspace", () => ({
  useWorkspace: () => ({ id: chosen, error: null, all: [] }),
  useWorkspaceLink: () => (path: string) => path,
}));
vi.mock("next/navigation", () => ({
  useRouter: () => ({ replace: vi.fn(), push: vi.fn() }),
  useSearchParams: () => new URLSearchParams(address),
  usePathname: () => "/balance",
}));

const Billing = () => (
  <WalletProvider>
    <Page />
  </WalletProvider>
);
const Shelf = (props: { units?: number }) => (
  <WalletProvider>
    <Buy {...props} />
  </WalletProvider>
);
const Paper = () => (
  <WalletProvider>
    <ReceiptPage id={OWN} />
  </WalletProvider>
);
const topups = vi.fn();
const balance = vi.fn();
const post = vi.fn();
const go = vi.fn();
const now = "2026-12-25T10:00:00Z";
const PAY = "https://pay.example.com/p1";
const GRID = 1_000_000_000;

const LABEL = "ioGrid balance 2222-2222";
const shop = (list: object[] = [], sells = true, broken = false) => ({
  sells,
  broken,
  test: false,
  label: LABEL,
  unit: String(GRID),
  unit_price: 8,
  currency: "USD",
  unit_minutes: 2,
  min_units: 10,
  max_units: 1000,
  topups: list,
});
const top = (state: string, more: object = {}) => ({
  id: `id of the one that is ${state}`,
  units: 50,
  amount: String(50 * GRID),
  price: 400,
  currency: "USD",
  state,
  added: "0",
  taken_back: "0",
  created_at: now,
  ...more,
});
const waiting = (more: object = {}) =>
  top("waiting", { id: OWN, pay_at: PAY, expires_at: "2026-12-25T10:15:00Z", ...more });

beforeEach(() => {
  chosen = WORKSPACE;
  address = "";
  window.localStorage.clear();
  window.sessionStorage.clear();
  balance.mockResolvedValue({
    available: String(100 * GRID),
    reserved: "0",
    frozen: false,
    price_per_minute: String(GRID / 2),
    low: false,
    lines: [],
  });
  const get = (path: string) => {
    if (path.includes("/provide/dashboard")) return Promise.resolve({ has_provider: false });
    if (path.includes("/customer/credit")) return Promise.reject(new ApiError(503, "unavailable", "no answer"));
    if (path.includes("/customer/phones")) return Promise.resolve({ phones: [], platforms: [] });
    if (path.includes("/provide/earnings?") || path.endsWith("/provide/earnings")) return Promise.reject(new ApiError(503, "unavailable", "no answer"));
    if (path.endsWith("/earnings/wallet")) return Promise.resolve({ network: "devnet", wallet: null });
    return path.includes("/billing/balance") ? balance(path) : topups(path);
  };
  vi.spyOn(api, "browserApi").mockReturnValue({ get: withHome(get), post } as unknown as ApiClient);
  vi.stubGlobal("location", { ...window.location, assign: go });
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  for (const f of [topups, balance, post, go]) f.mockReset();
});

const button = () => screen.findByRole("button", { name: /^(Pay|One moment)/ });
const input = () => screen.getByLabelText(/How many GRID/);
/** The button of an amount. */
const amount = (n: number) => screen.getByRole("button", { name: `${n} GRID` });
/** The price of the number, or what is wrong with it. */
const said = () => document.getElementById("tokens-sum")!;
const panel = () => screen.queryByTestId("returned");
/** The browser brings the page back as he has left it. */
const back = () => act(() => void window.dispatchEvent(Object.assign(new Event("pageshow"), { persisted: true })));
const passes = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));
/** The step that the payment is at, or nothing when all are done. */
const step = () => panel()!.querySelector('[aria-current="step"]')?.textContent ?? "";

describe("buying GRID", () => {
  it("shows no way to it where nothing is sold", async () => {
    topups.mockResolvedValueOnce(shop([], false));
    const { rerender, unmount } = render(<Billing />);
    await waitFor(() => expect(topups).toHaveBeenCalledWith(`/api/v1/customer/billing/topups?workspace_id=${WORKSPACE}`));
    await screen.findByTestId("available");
    expect(screen.queryByRole("link", { name: "Buy GRID" })).toBeNull();

    // A service from before this page, though this browser has seen GRID on sale here.
    topups.mockRejectedValueOnce(new ApiError(404, "not_found", "x"));
    chosen = "33333333-3333-4333-8333-333333333333";
    window.localStorage.setItem(`iogrid.buys-tokens.${chosen}`, "1");
    rerender(<Billing />);
    await waitFor(() => expect(topups).toHaveBeenCalledTimes(2));
    await screen.findByTestId("available");
    expect(screen.queryByRole("link", { name: "Buy GRID" })).toBeNull();

    chosen = null;
    rerender(<Billing />);
    expect(screen.queryByTestId("available")).toBeNull();
    expect(topups).toHaveBeenCalledTimes(2);
    unmount();

    // Whoever has the address of the page that sells reads why there is nothing.
    chosen = WORKSPACE;
    topups.mockResolvedValue(shop([], false));
    render(<Shelf />);
    expect(await screen.findByText(/There is nothing to buy here/)).toBeInTheDocument();
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("has one button to it on the page Balance where it is sold", async () => {
    topups.mockResolvedValue(shop());
    render(<Billing />);
    expect(await screen.findByRole("link", { name: "Buy GRID" })).toHaveAttribute("href", "/balance/buy");
  });

  it("says what it costs, sends the order and opens the page of Ping", async () => {
    topups.mockResolvedValue(shop());
    render(<Shelf />);
    await button();
    fireEvent.click(amount(250));
    expect(await button()).toHaveTextContent("Pay $20.00");
    expect(input()).toHaveValue("250");
    expect(amount(250)).toHaveAttribute("aria-pressed", "true");
    expect(amount(50)).toHaveAttribute("aria-pressed", "false");
    fireEvent.change(input(), { target: { value: "37" } });
    expect(await button()).toHaveTextContent("Pay $2.96");
    expect(screen.getByTestId("buy-tokens")).toHaveTextContent("Enough for at least 74 minutes with a phone.");
    // What he has then is his balance and the new ones.
    expect(screen.getByTestId("buy-tokens")).toHaveTextContent("Then you have 137 GRID.");

    // The answer is lost once. The second press is the same order. Back from the page of Ping, the next one is a new one.
    post.mockRejectedValueOnce(new Error("Failed to fetch")).mockResolvedValue(waiting());
    fireEvent.click(await button());
    expect(await screen.findByText(/There is no answer right now/)).toBeInTheDocument();
    expect(go).not.toHaveBeenCalled();
    fireEvent.click(await button());
    await waitFor(() => expect(go).toHaveBeenCalledWith(PAY));
    back();
    fireEvent.click(await button());
    await waitFor(() => expect(post).toHaveBeenCalledTimes(3));
    const sent = post.mock.calls.map(([path, body]) => {
      expect(path).toBe("/api/v1/customer/billing/topups");
      expect(body).toEqual({ id: expect.any(String), workspace_id: WORKSPACE, units: 37 });
      return body.id;
    });
    expect(sent[1]).toBe(sent[0]);
    expect(sent[2]).not.toBe(sent[0]);
  });

  it("offers four amounts, begins with 100, and keeps to what an address asks for", async () => {
    topups.mockResolvedValue(shop());
    const { unmount } = render(<Shelf />);
    expect(await button()).toHaveTextContent("Pay $8.00");
    expect(input()).toHaveValue("100");
    expect([25, 50, 100, 250].map((n) => amount(n).getAttribute("aria-pressed"))).toEqual(["false", "false", "true", "false"]);
    expect(input()).toHaveAttribute("aria-invalid", "false");
    expect(post).not.toHaveBeenCalled();
    unmount();
    for (const [units, value] of [
      [60, "60"],
      [3, "10"],
      [5000, "1000"],
    ] as const) {
      const { unmount: leave } = render(<Shelf units={units} />);
      await button();
      expect(input(), String(units)).toHaveValue(value);
      leave();
    }
  });

  it("sends one order when somebody presses twice", async () => {
    topups.mockResolvedValue(shop());
    post.mockReturnValue(new Promise(() => {}));
    render(<Shelf />);
    const b = await button();
    fireEvent.click(amount(50));
    fireEvent.click(b);
    fireEvent.click(b);
    expect(post).toHaveBeenCalledTimes(1);
    expect(b).toHaveTextContent("One moment");
  });

  it("sends no second order while the page of Ping loads, and a new one after \"Back\"", async () => {
    topups.mockResolvedValue(shop());
    post.mockResolvedValue(waiting());
    render(<Shelf />);
    const b = await button();
    fireEvent.click(b);
    await waitFor(() => expect(go).toHaveBeenCalledWith(PAY));
    expect(b).toHaveTextContent("One moment");
    fireEvent.click(b);
    fireEvent.submit(b.closest("form")!);
    expect(post).toHaveBeenCalledTimes(1);

    back();
    expect(b).toHaveTextContent(/^Pay \$/);
    fireEvent.click(b);
    expect(post).toHaveBeenCalledTimes(2);
    expect(post.mock.calls[1]![1].id).not.toBe(post.mock.calls[0]![1].id);
  });

  it("sends the same order when the page is loaded again in the middle of it", async () => {
    topups.mockResolvedValue(shop());
    post.mockReturnValueOnce(new Promise(() => {})).mockResolvedValue(waiting());
    const { unmount } = render(<Shelf />);
    fireEvent.click(await button());
    unmount();

    // The answer never came. The next one leads to the page of Ping, and he loads this page again before it is there.
    const again = render(<Shelf />);
    fireEvent.click(await button());
    await waitFor(() => expect(go).toHaveBeenCalledWith(PAY));
    again.unmount();
    const [first, second] = post.mock.calls.map(([, body]) => body.id);
    expect(second).toBe(first);

    topups.mockResolvedValue(shop([waiting({ id: first, units: 100, price: 800 })]));
    const last = render(<Shelf />);
    fireEvent.click(await button());
    await waitFor(() => expect(post).toHaveBeenCalledTimes(3));
    expect(post.mock.calls[2]![1].id).toBe(first);
    last.unmount();

    // It is paid: whoever buys again wants more.
    topups.mockResolvedValue(shop([top("added", { id: first, units: 100, price: 800 })]));
    render(<Shelf />);
    fireEvent.click(await button());
    await waitFor(() => expect(post).toHaveBeenCalledTimes(4));
    expect(post.mock.calls[3]![1].id).not.toBe(first);
  });

  it("sends nothing that is no whole number from 10 to 1,000, and says what is wrong", async () => {
    topups.mockResolvedValue(shop());
    render(<Shelf />);
    await button();
    for (const [value, says] of [
      ["", "Write a number from 10 to 1,000."],
      ["0", "From 10 GRID on."],
      ["9", "From 10 GRID on."],
      ["1001", "1,000 GRID at a time. You can buy as often as you like."],
      ["10.5", "Write a number from 10 to 1,000."],
      ["1,5", "Write a number from 10 to 1,000."],
      ["-10", "Write a number from 10 to 1,000."],
      ["1e2", "Write a number from 10 to 1,000."],
      ["fifty", "Write a number from 10 to 1,000."],
    ] as const) {
      fireEvent.change(input(), { target: { value } });
      expect(screen.queryByText(/Enough for/), value).toBeNull();
      fireEvent.click(await button());
      expect(said(), value).toHaveTextContent(says);
      expect(input()).toHaveAttribute("aria-invalid", "true");
      expect(input()).toHaveFocus();
    }
    expect(post).not.toHaveBeenCalled();
  });

  it("names a wrong number while it is written, but not at the first key", async () => {
    vi.useFakeTimers();
    topups.mockResolvedValue(shop());
    render(<Shelf />);
    await passes(0);
    fireEvent.change(input(), { target: { value: "5" } });
    expect(input()).toHaveAttribute("aria-invalid", "false"); // perhaps it becomes 500
    fireEvent.change(input(), { target: { value: "5000" } });
    await passes(700);
    expect(said()).toHaveTextContent("1,000 GRID at a time.");
    expect(input()).toHaveAttribute("aria-invalid", "true");
    fireEvent.change(input(), { target: { value: "500" } });
    expect(said()).toHaveTextContent("$40.00");
    expect(input()).toHaveAttribute("aria-invalid", "false");
    fireEvent.change(input(), { target: { value: "" } });
    await passes(700);
    expect(input()).toHaveAttribute("aria-invalid", "false"); // he has emptied it to write another one
  });

  it("takes a number as people write it", async () => {
    topups.mockResolvedValue(shop());
    render(<Shelf />);
    await button();
    for (const [value, price] of [
      ["10", "0.80"],
      ["1000", "80.00"],
      ["1,000", "80.00"],
      ["1 000", "80.00"],
      ["1\u00a0000", "80.00"],
      [" 25 ", "2.00"],
      ["0010", "0.80"],
    ] as const) {
      fireEvent.change(input(), { target: { value } });
      expect(await button(), value).toHaveTextContent(`Pay $${price}`);
      expect(input()).toHaveAttribute("aria-invalid", "false");
    }
    fireEvent.change(input(), { target: { value: "1,000" } });
    post.mockResolvedValue(waiting());
    fireEvent.click(await button());
    await waitFor(() => expect(post).toHaveBeenCalledWith(expect.any(String), expect.objectContaining({ units: 1000 })));
  });

  it("says before the press whether real money moves, and what the page of Ping will say", async () => {
    topups.mockResolvedValue({ ...shop(), test: true });
    const { unmount } = render(<Shelf />);
    await button();
    expect(screen.getByTestId("only-a-test")).toHaveTextContent("Today it is a test: no real money moves.");
    expect(screen.getByTestId("buy-tokens")).toHaveTextContent(`Its page says: ${LABEL}.`);
    unmount();

    topups.mockResolvedValue(shop());
    render(<Shelf />);
    await button();
    expect(screen.queryByTestId("only-a-test")).toBeNull();
    expect(screen.queryByText(/no real money/)).toBeNull();
  });

  it("says why there is no order, nothing opens, and the next press is a new one", async () => {
    topups.mockResolvedValue(shop());
    render(<Shelf />);
    await button();
    fireEvent.click(amount(50));
    const no = "Buying GRID is not possible right now. Nothing was charged, and we know about it.";
    for (const [error, text] of [
      [new ApiError(409, "not_possible", no), no],
      [new ApiError(409, "too_many_topups", "too many payments are not finished"), "too many payments are not finished."],
      [new ApiError(503, "billing_unavailable", "x"), "There is no answer right now. Nothing was charged."],
      [new ApiError(409, "other_content", "x"), "has arrived after all"],
    ] as const) {
      post.mockRejectedValueOnce(error);
      fireEvent.click(await button());
      await waitFor(() => expect(screen.getByTestId("buy-tokens")).toHaveTextContent(text));
      expect(await button()).toHaveTextContent("Pay $4.00"); // it does not hang
    }
    post.mockResolvedValueOnce(top("help"));
    topups.mockResolvedValue(shop([top("help")]));
    fireEvent.click(await button());
    expect(await screen.findByTestId("open-order")).toHaveTextContent("One of us looks at your order of 50 GRID. Do not pay for it again.");
    expect(go).not.toHaveBeenCalled();
    const ids = post.mock.calls.map(([, body]) => body.id);
    expect(new Set(ids.slice(0, 3)).size).toBe(3); // a refusal ends the order
    expect(ids[3]).toBe(ids[2]); // no answer does not
    expect(ids[4]).not.toBe(ids[3]); // that number belongs to another one
  });

  it("names an order that is still open, so that nobody buys twice what he has not paid", async () => {
    topups.mockResolvedValue(shop([waiting()]));
    render(<Shelf />);
    expect(await screen.findByTestId("open-order")).toHaveTextContent("You have an order of 50 GRID that is not paid yet.");
    expect(within(screen.getByTestId("open-order")).getByRole("link", { name: "See it" })).toHaveAttribute("href", "/balance");
  });

  it("tells every state once, the open ones above, also where nothing is sold any more", async () => {
    topups.mockResolvedValue(
      shop(
        [
          waiting(),
          top("added", { added: "50500000000" }),
          top("waiting", { id: "too late" }),
          top("checking"),
          top("expired"),
          top("given_up"),
          top("help"),
          top("help", { id: "wrong", wrong: true }),
          top("closed"),
          top("something new"),
        ],
        false,
      ),
    );
    render(<Billing />);
    await screen.findByTestId("unpaid"); // the history comes with the balance
    const rows = [...screen.getAllByTestId("top-up"), ...screen.getAllByTestId("unpaid-order")];
    const expected: [string, string][] = [
      ["Time is over for this order.", "If you have paid it after all, do not pay again: your GRID come by themselves."],
      ["On its way to you", "Do not pay for them again."],
      ["We look at it", "Do not pay again. If it takes long, write to us with the number id of the one that is help."],
      ["We look at it", "Another amount than the price has arrived."],
      ["We look at it", "Your money is not lost."],
      ["not paid in time", "If you have paid this one after all, do not pay again: your GRID come by themselves."],
      ["cancelled", "Nothing was charged."],
      ["closed", "write to us with the number id of the one that is closed"],
    ];
    expect(rows).toHaveLength(expected.length); // the newest one stands above them, and what was added is in the history
    rows.forEach((row, i) => {
      expect(row).toHaveTextContent("50 GRID");
      for (const text of expected[i]!) expect(row, String(i)).toHaveTextContent(text);
    });
    expect(within(screen.getByTestId("history")).getByText("Bought")).toBeInTheDocument();
    expect(panel()).toHaveAttribute("data-state", "waiting");
    expect(screen.getByRole("link", { name: "Continue to the payment" })).toHaveAttribute("href", PAY);
    const buttons = screen.getAllByRole("button").map((b) => b.textContent ?? "");
    expect(buttons.filter((b) => !b.startsWith("Save as a file"))).toEqual(["Cancel this order", "Close the order of 50 GRID"]);
    expect(screen.getAllByRole("progressbar")).toHaveLength(1);
  });

  it.each([
    [{ added: "50500000000" }, "50.5 GRID went into your balance."],
    [
      { added: String(30 * GRID), taken_back: String(20 * GRID) },
      "30 GRID went into your balance. 20 GRID were taken out again, for you got that money back.",
    ],
    [{ added: String(100 * GRID), twice: true }, "You have paid more than once, so you have got the GRID of each payment."],
    [
      { added: String(50 * GRID), late: true, test: true },
      "Your payment came after its time, and it counts all the same. It was a test payment: nobody was charged.",
    ],
  ])("says on the receipt what there is to know about a purchase: %#", async (more, says) => {
    topups.mockResolvedValue(shop([top("added", { id: OWN, ...more, receipt: PAY })]));
    render(<Paper />);
    const receipt = await screen.findByTestId("receipt");
    for (const part of says.split(/(?<=[a-z]\.) /)) expect(receipt).toHaveTextContent(part);
    const link = screen.getByRole("link", { name: /^Ping.s own receipt/ });
    expect(link).toHaveAttribute("href", PAY);
    expect(link).toHaveAttribute("rel", expect.stringContaining("noreferrer"));
    for (const word of ["taken out", "more than once", "test payment", "after its time"]) {
      if (!says.includes(word)) expect(receipt).not.toHaveTextContent(word);
    }
  });

  it("shows the receipt of a purchase after which twenty orders came to nothing", async () => {
    const later = Array.from({ length: 20 }, (_, i) => top("given_up", { id: `later ${i}` }));
    topups.mockResolvedValue(shop([...later, top("added", { id: OWN, added: String(50 * GRID), receipt: PAY })]));
    render(<Paper />);
    expect(await screen.findByRole("link", { name: /^Ping.s own receipt/ })).toHaveAttribute("href", PAY);
  });

  it("sells nothing to an account that has been stopped, and says why", async () => {
    balance.mockResolvedValue({ available: String(100 * GRID), reserved: "0", frozen: true, price_per_minute: String(GRID / 2), low: false, lines: [] });
    topups.mockResolvedValue(shop());
    render(<Shelf />);
    expect(await screen.findByText(/^Your GRID cannot be used right now/)).toHaveTextContent(
      "So nothing is sold here until that is over. Write to us, and we tell you why.",
    );
    expect(screen.getByRole("link", { name: "Write to us" })).toHaveAttribute("href", "/help");
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("says at each press what is wrong with the number", async () => {
    topups.mockResolvedValue(shop());
    render(<Shelf />);
    const pay = await button();
    fireEvent.change(input(), { target: { value: "5" } });
    fireEvent.click(pay);
    const once = said();
    expect(once).toHaveAttribute("role", "alert");
    expect(input()).toHaveFocus();
    fireEvent.click(pay);
    // Another element with the same words: that is what is read out once more.
    expect(said()).not.toBe(once);
    expect(said()).toHaveTextContent(once.textContent!);
    fireEvent.change(input(), { target: { value: "50" } });
    expect(said()).toHaveAttribute("role", "status");
    expect(post).not.toHaveBeenCalled();
  });

  it("shows a purchase once with its receipt, and what was never paid apart from it", async () => {
    balance.mockResolvedValue({
      available: String(50 * GRID),
      reserved: "0",
      frozen: false,
      price_per_minute: String(GRID / 2),
      low: false,
      lines: [{ id: "l1", kind: "topup", amount: String(50 * GRID), at: "2026-12-25T11:00:00Z", topup: OWN }],
    });
    const old = Array.from({ length: 12 }, (_, i) => top("expired", { id: `old ${i}` }));
    topups.mockResolvedValue(shop([top("added", { id: OWN, added: String(50 * GRID), receipt: PAY }), ...old]));
    render(<Billing />);
    const history = within(await screen.findByTestId("history"));
    await waitFor(() => expect(history.getAllByText("Bought")).toHaveLength(1));
    expect(history.getByText(/4\.00 dollars, paid with Ping\./)).toBeInTheDocument();
    expect(history.getByRole("link", { name: "receipt" })).toHaveAttribute("href", `/balance/receipt/${OWN}`);
    const never = await screen.findAllByTestId("unpaid-order");
    expect(never).toHaveLength(12);
    for (const row of never) expect(row).toHaveTextContent("not paid in time");
  });

  it("asks again while a payment is on its way, and no longer", async () => {
    vi.useFakeTimers();
    topups
      .mockResolvedValueOnce(shop([waiting()]))
      .mockResolvedValueOnce(shop([waiting()])) // and once more, after our service has looked for its payment
      .mockRejectedValueOnce(new ApiError(503, "billing_unavailable", "x"))
      .mockResolvedValueOnce(shop([top("checking", { id: OWN })]))
      .mockResolvedValue(shop([top("added", { id: OWN, added: String(50 * GRID) })]));
    render(<Billing />);
    await passes(0);
    expect(panel()).toHaveTextContent("Not paid yet");
    expect(screen.queryByTestId("top-up")).toBeNull(); // not a second time below
    await passes(6_000);
    expect(screen.getByText(/Your purchases cannot be read right now/)).toBeInTheDocument();
    expect(panel()).toHaveTextContent("Not paid yet");
    await passes(8_000);
    expect(panel()).toHaveTextContent("50 GRID are on their way.");
    expect(screen.queryByText(/cannot be read right now/)).toBeNull();
    const before = balance.mock.calls.length;
    await passes(9_000);
    expect(panel()).toBeNull(); // he did not come back from the page of Ping here
    expect(within(screen.getByTestId("history")).getByText("Bought")).toBeInTheDocument();
    expect(balance.mock.calls.length).toBeGreaterThan(before); // at once, not at its own next time
    await passes(600_000);
    expect(topups).toHaveBeenCalledTimes(5);

    // Somebody comes back to this tab.
    await act(async () => void document.dispatchEvent(new Event("visibilitychange")));
    expect(topups).toHaveBeenCalledTimes(6);
  });

  it("does not hide that the state cannot be read, but for who never saw anything to buy", async () => {
    const away = () => topups.mockRejectedValue(new ApiError(503, "billing_unavailable", "x"));
    const look = async () => {
      topups.mockClear();
      const { unmount } = render(<Billing />);
      await waitFor(() => expect(topups).toHaveBeenCalled());
      await screen.findByTestId("available");
      await act(async () => {});
      const says = screen.queryByText(/Your purchases cannot be read right now/) !== null;
      unmount();
      return says;
    };
    away();
    expect(await look()).toBe(false);

    for (const before of [shop(), shop([], false, true), shop([top("added")], false)]) {
      window.localStorage.clear();
      topups.mockResolvedValue(before);
      await look();
      away();
      expect(await look()).toBe(true);
    }
    topups.mockResolvedValue(shop([], false)); // it is not sold any more
    await look();
    away();
    expect(await look()).toBe(false);

    vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
      throw new Error("not in this window");
    });
    expect(await look()).toBe(true);
  });

  it("says that nothing can be bought while our connection is broken", async () => {
    topups.mockResolvedValue(shop([top("waiting")], false, true));
    const { unmount } = render(<Shelf />);
    expect(await screen.findByText(/GRID cannot be bought right now/)).toHaveTextContent("is not lost");
    expect(screen.queryByRole("button")).toBeNull();
    unmount();
    render(<Billing />);
    expect(await screen.findByTestId("returned")).toHaveTextContent("Time is over for this order.");
    expect(screen.getAllByRole("button").map((b) => b.textContent)).toEqual(["Close the order of 50 GRID"]);
  });
});

describe("coming back from the page of Ping", () => {
  const sent = () => topups.mock.calls.map(([path]) => new URL(path, "https://x").searchParams.get("returned"));

  it("says that the payment is being confirmed, and changes by itself", async () => {
    vi.useFakeTimers();
    // What Ping's page adds is nothing that this page reads.
    address = `workspace=${WORKSPACE}&topup=${OWN}&payment=pay_1&status=paid`;
    topups
      .mockResolvedValueOnce(shop([waiting()]))
      .mockResolvedValueOnce(shop([top("checking", { id: OWN })]))
      .mockResolvedValue(shop([top("added", { id: OWN, added: String(50 * GRID) })]));
    render(<Billing />);
    await passes(0);
    const card = () => within(screen.getByTestId("returned"));
    // Only Ping knows that a payment is on its way: that he is here again says nothing.
    expect(card().getByRole("heading")).toHaveTextContent("Not paid yet");
    expect(screen.queryByText(/are on their way/)).toBeNull();
    expect(screen.queryByText(/are here/)).toBeNull();

    await passes(4_000);
    expect(card().getByRole("heading")).toHaveTextContent("50 GRID are on their way.");
    expect(screen.getByTestId("returned")).toHaveAttribute("data-state", "checking");
    expect(card().queryByRole("link")).toBeNull(); // nobody shall pay for it a second time
    expect(card().queryByRole("button")).toBeNull();
    expect(step()).toContain("On its way to you");
    await passes(3_000);
    expect(step()).toContain("On its way to you");

    await passes(1_000);
    expect(card().getByRole("heading")).toHaveTextContent("50 GRID are here.");
    expect(screen.getByTestId("returned")).toHaveTextContent("You have 100 GRID.");
    expect(card().getByRole("link", { name: "Open a phone" })).toHaveAttribute(
      "href",
      `/phones?workspace=${WORKSPACE}`,
    );
    expect(step()).toBe("");
    expect(sent()).toEqual([OWN, OWN, OWN]);
    await passes(600_000);
    expect(topups).toHaveBeenCalledTimes(3);
  });

  it("does not speak of a payment where there is none: the order is still open", async () => {
    vi.useFakeTimers();
    address = `workspace=${WORKSPACE}&topup=${OWN}`;
    topups.mockResolvedValue(shop([waiting()]));
    render(<Billing />);
    await passes(0);
    await passes(120_000);
    const card = within(screen.getByTestId("returned"));
    expect(card.getByRole("heading")).toHaveTextContent("Not paid yet");
    expect(card.getByRole("link", { name: "Continue to the payment" })).toHaveAttribute("href", PAY);
    expect(card.getByRole("button", { name: "Cancel this order" })).toBeInTheDocument();
    expect(card.getByText(/We have no payment for 50 GRID, 4\.00 dollars, yet/)).toBeInTheDocument();
    expect(card.queryByRole("list")).toBeNull();
    expect(screen.queryByText(/on their way|are here|takes longer/)).toBeNull();

    // He pays the same one after all: one payment, one credit.
    topups.mockResolvedValue(shop([top("added", { id: OWN, added: String(50 * GRID) })]));
    await passes(60_000);
    expect(card.getByRole("heading")).toHaveTextContent("50 GRID are here.");
    expect(screen.queryByTestId("top-up")).toBeNull();
    expect(post).not.toHaveBeenCalled();
  });

  it("says after a minute that a confirmation takes long, and never that it is there", async () => {
    vi.useFakeTimers();
    address = `topup=${OWN}`;
    topups.mockResolvedValue(shop([top("checking", { id: OWN })]));
    render(<Billing />);
    await passes(0);
    expect(panel()).toHaveTextContent("About a minute. You may leave this page.");
    await passes(120_000);
    expect(panel()).toHaveTextContent("It takes longer than the usual minute. It cannot get lost");
    expect(step()).toContain("On its way to you");
  });

  it("leaves the message of an older order when a new one is open", async () => {
    address = `topup=${OWN}`;
    const other = "55555555-5555-4555-8555-555555555555";
    topups.mockResolvedValue(shop([waiting({ id: other }), top("added", { id: OWN, added: String(50 * GRID) })]));
    render(<Billing />);
    expect(await screen.findByTestId("returned")).toHaveTextContent("Not paid yet");
    expect(screen.queryByText(/50 GRID are here/)).toBeNull();
    expect(screen.getAllByTestId("top-up")).toHaveLength(1);
  });

  it("tells every other end with its next step", async () => {
    address = `topup=${OWN.toUpperCase()}`;
    for (const [state, title, text] of [
      ["expired", "Time is over for this order.", "50 GRID, 4.00 dollars. If you have paid it after all, do not pay again"],
      ["help", "50 GRID: We look at it", "Do not pay again."],
      ["taken_back", "50 GRID: Taken back", "You got your money back"],
      ["closed", "50 GRID: Closed", `write to us with the number ${OWN}`],
    ]) {
      topups.mockResolvedValue(shop([top(state!, { id: OWN })]));
      const { unmount } = render(<Billing />);
      const card = await screen.findByTestId("returned");
      expect(within(card).getByRole("heading")).toHaveTextContent(title!);
      expect(card).toHaveTextContent(text!);
      expect(within(card).queryByRole("progressbar")).toBeNull();
      unmount();
    }
  });

  it("shows nothing for a purchase of somebody else, or for an invented one", async () => {
    topups.mockResolvedValue(shop([top("added", { added: String(50 * GRID) })]));
    for (const id of [OWN, "nonsense", "%3Cb%3E", ""]) {
      topups.mockClear();
      address = `topup=${id}&payment=pay_1`;
      const { container, unmount } = render(<Billing />);
      await screen.findByText("Bought");
      expect(screen.queryByTestId("returned"), id).toBeNull();
      expect(container.textContent).not.toContain(id || "are on their way");
      expect(sent()).toEqual([id === OWN ? OWN : null]);
      unmount();
    }
  });
});

describe("an order that is paid in another tab", () => {
  const books = (grid: number, lines: object[] = []) => ({
    available: String(grid * GRID),
    reserved: "0",
    frozen: false,
    price_per_minute: String(GRID / 2),
    low: false,
    lines,
  });
  const LINE = { id: 1, kind: "topup", amount: String(50 * GRID), at: now, topup: OWN };
  const added = () => top("added", { id: OWN, added: String(50 * GRID) });
  const way = () => screen.queryByRole("link", { name: "Continue to the payment" });
  const turns = (to: "hidden" | "visible") => {
    vi.spyOn(document, "visibilityState", "get").mockReturnValue(to);
    return act(async () => void document.dispatchEvent(new Event("visibilitychange")));
  };
  /** An answer that comes when the test wants it. */
  const late = () => {
    let come!: (value: object) => void;
    const answer = new Promise<object>((resolve) => (come = resolve));
    return { answer, comes: (value: object) => act(async () => come(value)) };
  };
  /** What stood on the page after each change of it: the balance, and what is said of the order. */
  const watch = () => {
    const stood: string[] = [];
    const look = () => {
      const said = `${screen.queryByTestId("available")?.textContent}, ${panel()?.dataset.state ?? "no open order"}`;
      if (stood.at(-1) !== said) stood.push(said);
    };
    const observer = new MutationObserver(look);
    observer.observe(document.body, { subtree: true, childList: true, characterData: true, attributes: true });
    look();
    return stood;
  };
  const begins = async () => {
    vi.useFakeTimers();
    topups.mockResolvedValue(shop([waiting()]));
    render(<Billing />);
    await passes(0);
    expect(panel()).toHaveTextContent("Not paid yet");
    expect(way()).toHaveAttribute("href", PAY);
    return watch();
  };

  it("is no open order any more as soon as the balance has its tokens, though the list of orders comes later", async () => {
    const stood = await begins();
    const list = late();
    topups.mockReturnValue(list.answer);
    balance.mockResolvedValue(books(150, [LINE]));
    await passes(20_000);
    expect(stood).toEqual(["100, waiting", "150, no open order"]);
    expect(way()).toBeNull();
    expect(within(screen.getByTestId("history")).getAllByText("Bought")).toHaveLength(1);
    expect(screen.queryByTestId("top-up")).toBeNull();
    await list.comes(shop([added()]));
    await passes(0);
    expect(stood).toHaveLength(2);
  });

  it("asks for the rest at once when the balance knows first, and says it to whoever is back from Ping", async () => {
    address = `topup=${OWN}`;
    const stood = await begins();
    balance.mockResolvedValue(books(150, [LINE]));
    const list = late();
    await passes(19_000);
    topups.mockClear();
    topups.mockReturnValue(list.answer);
    await passes(1_000);
    expect(topups).toHaveBeenCalled();
    expect(panel()).toHaveTextContent(/50 GRID are here\.\s*You have 150 GRID\./);
    await list.comes(shop([{ ...added(), test: true }]));
    await passes(0);
    expect(panel()).toHaveTextContent(/50 GRID are here\.\s*You have 150 GRID\./);
    expect(panel()).toHaveTextContent("It was a test payment");
    expect(stood).toEqual(["100, waiting", "150, added"]);
  });

  it("says on the page that is still open what is here now when it is paid a second time", async () => {
    address = `topup=${OWN}`;
    vi.useFakeTimers();
    topups.mockResolvedValue(shop([added()]));
    balance.mockResolvedValue(books(150, [LINE]));
    render(<Billing />);
    await passes(0);
    const card = panel();
    const twice = "You have paid more than once, so you have got the GRID of each payment.";
    expect(card).toHaveTextContent(/50 GRID are here\.\s*You have 150 GRID\./);
    expect(card).not.toHaveTextContent(twice);
    const stood = watch();
    await passes(60_000);
    topups.mockClear();
    const list = late();
    topups.mockReturnValue(list.answer);
    balance.mockResolvedValue(books(200, [{ ...LINE, id: 2 }, LINE]));
    await passes(20_000);
    const says = () => {
      expect(panel(), "the same card at the same place").toBe(card);
      expect(within(card!).getByRole("heading")).toHaveTextContent("100 GRID are here.");
      expect(card).toHaveTextContent("You have 200 GRID.");
      expect(card!.textContent!.split(twice)).toHaveLength(2);
      expect(stood, "one change, and the order was never on its way again").toEqual(["150, added", "200, added"]);
    };
    says();
    expect(topups, "the list is asked for the rest").toHaveBeenCalled();
    await list.comes(shop([{ ...added(), added: String(100 * GRID), twice: true }]));
    await passes(0);
    says();
    const asked = topups.mock.calls.length;
    await passes(300_000);
    says();
    expect(topups, "and not for ever").toHaveBeenCalledTimes(asked);
  });

  it("is not called added before the balance has its tokens, and nobody can pay it again meanwhile", async () => {
    const stood = await begins();
    const money = late();
    balance.mockReturnValue(money.answer);
    topups.mockResolvedValue(shop([added()]));
    await passes(6_000);
    expect(panel()).toHaveTextContent("50 GRID are on their way.");
    expect(way()).toBeNull();
    await money.comes(books(150, [LINE]));
    expect(stood).toEqual(["100, waiting", "100, checking", "150, no open order"]);
  });

  it("is called added when the balance cannot be read", async () => {
    address = `topup=${OWN}`;
    await begins();
    balance.mockRejectedValue(new ApiError(503, "unavailable", ""));
    topups.mockResolvedValue(shop([added()]));
    await passes(6_000);
    expect(panel()).toHaveTextContent("50 GRID are here.");
    expect(panel()).not.toHaveTextContent("You have");
    expect(screen.getByText(/We cannot reach ioGrid right now, and try again/)).toBeInTheDocument();
  });

  it("does not take an old purchase for a new one when its line is too old to be listed", async () => {
    vi.useFakeTimers();
    const old = top("added", { id: "old", added: String(50 * GRID) });
    topups.mockResolvedValue(shop([waiting(), old]));
    render(<Billing />);
    await passes(0);
    const money = late();
    balance.mockReturnValue(money.answer);
    topups.mockResolvedValue(shop([added(), old]));
    await passes(6_000);
    expect(within(screen.getByTestId("history")).getAllByText("Bought")).toHaveLength(1);
    expect(panel()).toHaveAttribute("data-state", "checking");
  });

  it.each([
    ["he comes back to this tab", () => turns("visible")],
    ["the browser shows the page as it was", () => act(async () => void window.dispatchEvent(Object.assign(new Event("pageshow"), { persisted: true })))],
  ])("cannot be paid until our service has looked for its payment, when %s", async (_, back) => {
    await begins();
    if (back.toString().includes("visible")) {
      await turns("hidden");
      expect(way(), "already when he goes").not.toHaveAttribute("href");
    }
    const list = late();
    topups.mockClear();
    balance.mockClear();
    topups.mockReturnValue(list.answer);
    await back();
    expect(topups.mock.calls[0]![0], "it reads the payment at Ping").toContain(`&returned=${OWN}`);
    expect(balance).toHaveBeenCalledOnce();
    expect(way()).toHaveAttribute("aria-disabled", "true");
    expect(way()).not.toHaveAttribute("href");
    expect(panel()).toHaveTextContent("do not pay again");
    await list.comes(shop([waiting()]));
    expect(way()).toHaveAttribute("href", PAY);
    expect(way()).toHaveAttribute("aria-disabled", "false");
    expect(panel()).toHaveTextContent("We have no payment for 50 GRID, 4.00 dollars, yet.");
  });

  it.each([
    ["an error", () => Promise.reject(new ApiError(503, "unavailable", ""))],
    ["no such workspace", () => Promise.reject(new ApiError(404, "not_found", ""))],
    ["a dead connection", () => new Promise(() => {})],
  ])("cannot be paid while there is no answer, and can again when there is one: %s", async (_, no) => {
    await begins();
    topups.mockImplementation(no);
    await passes(26_000);
    expect(panel()).toHaveTextContent("Not paid yet");
    expect(way()).not.toHaveAttribute("href");
    const asked = topups.mock.calls.length;
    await passes(120_000);
    expect(topups.mock.calls.length, "it keeps trying").toBeGreaterThan(asked + 1);
    expect(topups.mock.calls.length, "slowly").toBeLessThan(asked + 20);
    topups.mockResolvedValue(shop([waiting()]));
    await passes(45_000);
    expect(way()).toHaveAttribute("href", PAY);
  });

  it("is asked for at Ping before it can be paid, each open one, also on a page that was just loaded", async () => {
    vi.useFakeTimers();
    const older = waiting({ id: "older", pay_at: `${PAY}/older` });
    const [mine, its] = [late(), late()];
    topups.mockImplementation((path: string) =>
      path.endsWith(`&returned=${OWN}`) ? mine.answer : path.endsWith("&returned=older") ? its.answer : Promise.resolve(shop([waiting(), older])),
    );
    render(<Billing />);
    await passes(0);
    const ways = () => screen.getAllByRole("link", { name: "Continue to the payment" }).map((l) => l.getAttribute("href"));
    const below = () => screen.getByTestId("top-up");
    expect(ways()).toEqual([null, null]);
    expect(within(panel()!).getByRole("status")).toHaveTextContent("One moment: we are looking whether your payment is here.");
    expect(within(below()).getByRole("status")).toHaveTextContent("One moment: we are looking whether it is paid already.");
    await mine.comes(shop([waiting(), older]));
    expect(ways()).toEqual([PAY, null]);
    expect(within(panel()!).getByRole("status")).toHaveTextContent("We have no payment for 50 GRID, 4.00 dollars, yet.");
    // The older one is paid: its message had not come.
    await its.comes(shop([waiting(), top("checking", { id: "older" })]));
    expect(ways()).toEqual([PAY]);
    expect(below()).toHaveTextContent("On its way to you");
  });

  it("is not added beside the balance of before, when that is read first", async () => {
    address = `topup=${OWN}`;
    vi.useFakeTimers();
    const [list, money] = [late(), late()];
    topups.mockReturnValue(list.answer);
    balance.mockResolvedValueOnce(books(100)).mockReturnValue(money.answer);
    render(<Billing />);
    await passes(0);
    expect(screen.getByTestId("available")).toHaveTextContent("100");
    await list.comes(shop([added()]));
    expect(panel()).toHaveTextContent("50 GRID are on their way.");
    await money.comes(books(150, [LINE]));
    expect(panel()).toHaveTextContent(/50 GRID are here\.\s*You have 150 GRID\./);
  });

  it("is added at once when the lines do not reach back to it", async () => {
    vi.useFakeTimers();
    const lines = Array.from({ length: 50 }, (_, i) => ({ id: 100 - i, kind: "close", amount: "-1", minutes: 1, at: "2026-12-26T10:00:00Z" }));
    balance.mockResolvedValueOnce(books(100, lines)).mockReturnValue(new Promise(() => {}));
    topups.mockResolvedValue(shop([added()]));
    render(<Billing />);
    await passes(0);
    expect(panel()).toBeNull();
    expect(screen.getByRole("button", { name: "Show older ones" })).toBeVisible();
  });
});

describe("an order that is not wanted any more", () => {
  const cancel = async () => fireEvent.click(await screen.findByRole("button", { name: "Cancel this order" }));

  it("goes when it is cancelled, and money that comes in after all still counts", async () => {
    vi.useFakeTimers();
    topups.mockResolvedValue(shop([waiting()]));
    post.mockResolvedValue({ canceled: true });
    render(<Billing />);
    await passes(0);
    topups.mockResolvedValue(shop([top("given_up", { id: OWN })]));
    fireEvent.click(screen.getByRole("button", { name: "Cancel this order" }));
    await passes(0);
    expect(post).toHaveBeenCalledExactlyOnceWith(`/api/v1/customer/billing/topups/${OWN}/cancel`, {
      workspace_id: WORKSPACE,
    });
    const notice = screen.getByText("The order is cancelled. Nothing was charged. If the payment tab is still open, close it.");
    expect(notice).toHaveFocus();
    expect(panel()).toBeNull();
    expect(screen.getAllByTestId("unpaid-order")).toHaveLength(1); // only among those that were never paid
    expect(screen.getByTestId("unpaid")).toHaveTextContent("50 GRID, cancelled");

    topups.mockResolvedValue(shop([top("added", { id: OWN, added: String(50 * GRID), late: true })]));
    await act(async () => void document.dispatchEvent(new Event("visibilitychange")));
    await passes(0);
    expect(panel()).toHaveTextContent(/50 GRID are here\.\s*You have 100 GRID\./);
    expect(panel()).toHaveTextContent("Your payment came after its time, and it counts all the same.");
    expect(screen.queryByText(/The order is cancelled/)).toBeNull();
  });

  it("does not go when somebody is just paying it", async () => {
    topups.mockResolvedValueOnce(shop([waiting()])).mockResolvedValue(shop([top("checking", { id: OWN })]));
    post.mockResolvedValue({ canceled: false });
    render(<Billing />);
    await cancel();
    expect(await screen.findByText("50 GRID are on their way.")).toBeInTheDocument();
    expect(screen.queryByText(/The order is cancelled/)).toBeNull();
  });

  it("stays when there is no answer, and says so", async () => {
    topups.mockResolvedValue(shop([waiting()]));
    post.mockRejectedValue(new ApiError(503, "billing_unavailable", "x"));
    render(<Billing />);
    await cancel();
    expect(await screen.findByText(/could not be cancelled right now, and nothing has changed/)).toHaveAttribute("role", "alert");
    expect(panel()).toHaveTextContent("Not paid yet");
    expect(screen.queryByText(/The order is cancelled/)).toBeNull();
  });

  it("says so too when it was cancelled on the page of Ping", async () => {
    address = `topup=${OWN}`;
    topups.mockResolvedValue(shop([top("given_up", { id: OWN })]));
    render(<Billing />);
    expect(await screen.findByText("The order is cancelled. Nothing was charged.")).toBeInTheDocument();
    expect(panel()).toBeNull();
    expect(await screen.findByTestId("unpaid")).toHaveTextContent("50 GRID, cancelled");
  });
});

describe("the time of a purchase", () => {
  const LINE = { id: 1, kind: "topup", amount: String(50 * GRID), at: "2026-12-25T11:20:00Z", topup: OWN };
  const facts = async () => {
    const receipt = await screen.findByTestId("receipt");
    return Object.fromEntries([...receipt.querySelectorAll("dt")].map((dt) => [dt.textContent, dt.nextElementSibling?.textContent]));
  };

  it("is when it was paid, on the receipt as in the list, and the receipt adds when it was ordered", async () => {
    topups.mockResolvedValue(shop([top("added", { id: OWN, added: String(50 * GRID), late: true })]));
    balance.mockResolvedValue({ ...(await balance()), lines: [LINE] });
    const { unmount } = render(<Paper />);
    expect(await facts()).toMatchObject({ "Paid on": whenOf(LINE.at), Ordered: whenOf(now) });
    unmount();
    render(<Billing />);
    const line = (await within(await screen.findByTestId("history")).findByText("Bought")).closest("li")!;
    expect(line).toHaveTextContent(whenOf(LINE.at));
    expect(line).toHaveTextContent("4.00 dollars, paid late with Ping.");
  });

  it.each<[string, object, Record<string, string | undefined>, boolean]>([
    ["paid", { added: String(50 * GRID) }, { Balance: LABEL, Kind: undefined }, true],
    ["a test", { added: String(50 * GRID), test: true }, { Balance: LABEL, Kind: "Test payment, nobody was charged" }, true],
    ["given back", { state: "taken_back", taken_back: String(50 * GRID) }, { Balance: LABEL }, true],
    ["never paid", { state: "expired" }, { Balance: LABEL, Paid: undefined }, false],
  ])("says whose balance it was for, and that it is no tax invoice: %s", async (_, order, says, receipt) => {
    topups.mockResolvedValue(shop([top("added", { id: OWN, ...order })]));
    render(<Paper />);
    const rows = await facts();
    expect(Object.fromEntries(Object.keys(says).map((name) => [name, rows[name]]))).toEqual(says);
    expect(screen.queryAllByText("This is a receipt, not a tax invoice.")).toHaveLength(receipt ? 1 : 0);
  });

  it("is not made up where only the time of the order is known", async () => {
    topups.mockResolvedValue(shop([top("added", { id: OWN, added: String(50 * GRID) })]));
    const { unmount } = render(<Paper />);
    const known = await facts();
    expect(known).toMatchObject({ Ordered: whenOf(now) });
    expect(known).not.toHaveProperty("Paid on");
    unmount();
    render(<Billing />);
    expect(await within(await screen.findByTestId("history")).findByText(/paid with Ping\./)).toBeInTheDocument();
    expect(screen.getByTestId("history")).toHaveTextContent(`Ordered ${whenOf(now)}`);
  });

  const SECOND = { ...LINE, id: 2, at: "2026-12-25T11:31:00Z" };
  const both = `${whenOf(LINE.at)} and ${whenOf(SECOND.at)}`;
  const grids = (n: number) => String(n * GRID);
  it.each<[string, object, object[], Record<string, string | undefined>]>([
    ["one payment", { added: grids(50) }, [LINE], { Bought: "50 GRID", Paid: "4.00 dollars, with Ping", "Paid on": whenOf(LINE.at) }],
    ["two payments", { added: grids(100), twice: true }, [SECOND, LINE], { Bought: "100 GRID", Paid: "8.00 dollars, in 2 payments, with Ping", "Paid on": both }],
    ["a second one that only the balance knows of", { added: grids(50) }, [SECOND, LINE], { Bought: "100 GRID", Paid: "8.00 dollars, in 2 payments, with Ping", "Paid on": both }],
    ["two, one of them given back", { added: grids(50), taken_back: grids(50), twice: true }, [SECOND, LINE], { Bought: "100 GRID", Paid: "8.00 dollars, in 2 payments, with Ping", "Paid on": both }],
    ["two, both older than the list", { added: grids(100), twice: true }, [], { Bought: "100 GRID", Paid: "8.00 dollars, in 2 payments, with Ping", "Paid on": undefined }],
    ["two, one older than the list", { added: grids(100), twice: true }, [SECOND], { Bought: "100 GRID", Paid: "8.00 dollars, in 2 payments, with Ping", "Paid on": undefined }],
    // One of us can book another amount by hand. What was paid for it is not known here.
    ["two, one of another amount", { added: grids(80), twice: true }, [{ ...SECOND, amount: grids(30) }, LINE], { Bought: "80 GRID", Paid: "More than once, with Ping", "Paid on": both }],
    ["two that only look like three", { added: grids(150), twice: true }, [{ ...SECOND, amount: grids(100) }, LINE], { Bought: "150 GRID", Paid: "More than once, with Ping", "Paid on": both }],
    ["two that look like two whole ones, one of them older than the list", { added: grids(100), twice: true }, [{ ...SECOND, amount: grids(30) }], { Bought: "100 GRID", Paid: "More than once, with Ping", "Paid on": undefined }],
    ["one of another amount", { added: grids(30) }, [{ ...LINE, amount: grids(30) }], { Bought: "30 GRID", Paid: "With Ping", "Paid on": whenOf(LINE.at) }],
    ["one of another amount, older than the list", { added: grids(30) }, [], { Bought: "30 GRID", Paid: "With Ping", "Paid on": undefined }],
    ["one, a part of it given back", { added: grids(30), taken_back: grids(20) }, [LINE], { Bought: "50 GRID", Paid: "4.00 dollars, with Ping", "Paid on": whenOf(LINE.at) }],
  ])("the rows of the receipt count every payment: %s", async (_, order, lines, says) => {
    topups.mockResolvedValue(shop([top("added", { id: OWN, ...order })]));
    balance.mockResolvedValue({ ...(await balance()), lines });
    render(<Paper />);
    const rows = await facts();
    expect(Object.fromEntries(Object.keys(says).map((name) => [name, rows[name]]))).toEqual(says);
  });
});

describe("an order whose time is over", () => {
  const NEWER = "55555555-5555-4555-8555-555555555555";
  const ago = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString();
  const line = (topup: string, grid: number, at: string, id: number) => ({ id, kind: "topup", amount: String(grid * GRID), at, topup });
  const has = (grid: number, lines: object[]) => ({
    available: String(grid * GRID),
    reserved: "0",
    frozen: false,
    price_per_minute: String(GRID / 2),
    low: false,
    lines,
  });

  it("says that its GRID are here when it is paid after all, though a newer order is done", async () => {
    vi.useFakeTimers();
    address = `topup=${OWN}`; // "Back to ioGrid" on the page of Ping
    const newer = top("added", { id: NEWER, units: 250, amount: String(250 * GRID), added: String(250 * GRID), created_at: ago(55) });
    const older = { id: OWN, created_at: ago(62), expires_at: ago(2) };
    topups.mockResolvedValue(shop([newer, top("expired", older)]));
    balance.mockResolvedValue(has(350, [line(NEWER, 250, ago(54), 1)]));
    render(<Billing />);
    await passes(0);

    topups.mockResolvedValue(shop([newer, top("added", { ...older, added: String(50 * GRID), late: true })]));
    balance.mockResolvedValue(has(400, [line(OWN, 50, ago(0), 2), line(NEWER, 250, ago(54), 1)]));
    await passes(61_000);
    expect(panel()).toHaveTextContent(/50 GRID are here\.\s*You have 400 GRID\./);
    expect(panel()).toHaveTextContent("Your payment came after its time, and it counts all the same.");
  });

  const close = () => screen.getByRole("button", { name: /^Close/ });
  const run = (more: object = {}) => top("expired", { id: OWN, created_at: ago(61), expires_at: ago(1), ...more });

  it("stays where it stood, says so, and goes when its GRID are here", async () => {
    vi.useFakeTimers();
    topups.mockResolvedValue(shop([waiting({ created_at: ago(59), expires_at: ago(-1) })]));
    render(<Billing />);
    await passes(0);
    const card = panel();
    expect(card).toHaveTextContent("Not paid yet");
    // First only the way to pay is gone, and then our service calls it unpaid. For him that is one and the same.
    for (const order of [top("waiting", { id: OWN, created_at: ago(61), expires_at: ago(1) }), run()]) {
      topups.mockResolvedValue(shop([order]));
      await passes(61_000);
      expect(panel()).toBe(card);
      expect(within(card!).getByRole("status")).toHaveTextContent(
        "Time is over for this order.50 GRID, 4.00 dollars. If you have paid it after all, do not pay again: your GRID come by themselves.",
      );
      expect(screen.queryByRole("link", { name: "Continue to the payment" })).toBeNull();
      expect(screen.queryByTestId("unpaid-order")).toBeNull(); // not a second time below
    }
    topups.mockResolvedValue(shop([run({ state: "added", added: String(50 * GRID), late: true })]));
    await passes(61_000);
    expect(panel()).toBe(card);
    expect(card).toHaveTextContent("50 GRID are here.");
    expect(screen.queryByText(/Time is over/)).toBeNull();
    const asked = topups.mock.calls.length;
    await passes(300_000);
    expect(topups).toHaveBeenCalledTimes(asked);
  });

  it("is not over as long as it has time, though it cannot be paid right now", async () => {
    vi.useFakeTimers();
    topups.mockResolvedValue(shop([top("waiting", { id: OWN, created_at: ago(5), expires_at: ago(-55) })]));
    render(<Billing />);
    await passes(0);
    expect(panel()).toHaveTextContent("Not paid yet");
    expect(panel()).toHaveTextContent("It cannot be paid right now. We look again by ourselves.");
    expect(screen.queryByText(/Time is over/)).toBeNull();
    const way = () => screen.getByRole("link", { name: "Continue to the payment" });
    expect(way()).toHaveAttribute("aria-disabled", "true");
    expect(way()).not.toHaveAttribute("href");

    topups.mockResolvedValue(shop([waiting({ created_at: ago(5), expires_at: ago(-55) })]));
    await passes(61_000);
    expect(panel()).not.toHaveTextContent("It cannot be paid right now");
    expect(way()).toHaveAttribute("href", PAY);
  });

  it("is not asked about any more after a day", async () => {
    vi.useFakeTimers();
    topups.mockResolvedValue(shop([run({ created_at: ago(24 * 60 + 58), expires_at: ago(24 * 60 - 2) })]));
    render(<Billing />);
    await passes(0);
    expect(panel()).toHaveTextContent("Time is over for this order.");
    const first = topups.mock.calls.length;
    await passes(65_000);
    expect(topups.mock.calls.length, "it still looks").toBeGreaterThan(first);
    await passes(180_000);
    const asked = topups.mock.calls.length;
    await passes(600_000);
    expect(topups).toHaveBeenCalledTimes(asked);
  });

  it("goes when it is closed, for good, and says it all the same when its GRID come after that", async () => {
    vi.useFakeTimers();
    topups.mockResolvedValue(shop([run()]));
    const { unmount } = render(<Billing />);
    await passes(0);
    fireEvent.click(close());
    expect(panel()).toBeNull();
    expect(document.getElementById("page")).toHaveFocus();
    expect(screen.getByTestId("unpaid")).toHaveTextContent("50 GRID, not paid in time");
    const asked = topups.mock.calls.length;
    await passes(300_000);
    expect(topups).toHaveBeenCalledTimes(asked + 1); // what was planned already, and nothing after it
    unmount();

    render(<Billing />);
    await passes(0);
    expect(panel()).toBeNull();
    topups.mockResolvedValue(shop([run({ state: "added", added: String(50 * GRID), late: true })]));
    await act(async () => void document.dispatchEvent(new Event("visibilitychange")));
    await passes(0);
    expect(panel()).toHaveTextContent("50 GRID are here.");
  });

  it("stands below a newer order, and each is closed by itself", async () => {
    vi.useFakeTimers();
    topups.mockResolvedValue(shop([waiting({ id: NEWER, created_at: ago(5), expires_at: ago(-55) }), run()]));
    render(<Billing />);
    await passes(0);
    expect(panel()).toHaveTextContent("Not paid yet");
    const below = screen.getByTestId("top-up");
    expect(within(below).getByRole("heading")).toHaveTextContent("Time is over for this order.");
    expect(below).toHaveTextContent(`50 GRID, 4.00 dollars, ordered ${whenOf(run().created_at)}. If you have paid it after all`);
    expect(screen.queryByTestId("unpaid-order")).toBeNull();
    fireEvent.click(close());
    expect(screen.queryByTestId("top-up")).toBeNull();
    expect(panel()).toHaveTextContent("Not paid yet");
  });

  it("says nothing any more by itself after a day", async () => {
    topups.mockResolvedValue(shop([run({ created_at: ago(26 * 60), expires_at: ago(25 * 60) })]));
    render(<Billing />);
    expect(await screen.findByTestId("unpaid")).toHaveTextContent("50 GRID, not paid in time");
    expect(panel()).toBeNull();
  });
});
