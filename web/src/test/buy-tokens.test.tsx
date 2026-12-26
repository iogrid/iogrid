/**
 * Buying tokens on /balance. What the person sees comes from our own service alone,
 * on every load of the page, and never from the address he comes back to.
 */
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Billing as Page } from "@/app/customer/billing/billing";
import * as api from "@/lib/api";
import { ApiError, type ApiClient } from "@/lib/api";
import { WalletProvider } from "@/lib/wallet";
import { withHome } from "./home-answer";

const WORKSPACE = "22222222-2222-4222-8222-222222222222";
const OWN = "44444444-4444-4444-8444-444444444444";
let chosen: string | null = WORKSPACE;
let address = "";
vi.mock("@/lib/use-workspace", () => ({ useWorkspace: () => ({ id: chosen, error: null, all: [] }) }));
vi.mock("next/navigation", () => ({
  useSearchParams: () => new URLSearchParams(address),
  usePathname: () => "/balance",
}));

const Billing = () => (
  <WalletProvider>
    <Page />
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
/** The button of an amount, with its price. */
const amount = (n: number) => screen.getByRole("button", { name: new RegExp(`^${n} GRID `) });
/** What is said about the number itself. */
const mistake = () => document.getElementById("tokens-error")!;
const panel = () => screen.queryByTestId("returned");
const passes = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));
const steps = () => screen.getByRole("progressbar", { name: "From your order to your balance" });

describe("buying tokens", () => {
  it("shows no word of it where nothing is sold", async () => {
    topups.mockResolvedValueOnce(shop([], false));
    const { rerender } = render(<Billing />);
    await waitFor(() => expect(topups).toHaveBeenCalledWith(`/api/v1/customer/billing/topups?workspace_id=${WORKSPACE}`));
    await screen.findByTestId("available");
    expect(screen.queryByTestId("buy-tokens")).toBeNull();
    expect(screen.queryByText(/Buy tokens/)).toBeNull();

    // A service from before this page, though this browser has seen tokens on sale here.
    topups.mockRejectedValueOnce(new ApiError(404, "not_found", "x"));
    chosen = "33333333-3333-4333-8333-333333333333";
    window.localStorage.setItem(`iogrid.buys-tokens.${chosen}`, "1");
    rerender(<Billing />);
    await waitFor(() => expect(topups).toHaveBeenCalledTimes(2));
    await screen.findByTestId("available");
    expect(screen.queryByTestId("buy-tokens")).toBeNull();

    chosen = null;
    rerender(<Billing />);
    expect(screen.queryByTestId("balance")).toBeNull();
    expect(topups).toHaveBeenCalledTimes(2);
  });

  it("says what it costs, sends the order and opens the page of Ping", async () => {
    topups.mockResolvedValue(shop());
    render(<Billing />);
    await button();
    fireEvent.click(amount(250));
    expect(await button()).toHaveTextContent("Pay $20.00");
    expect(input()).toHaveValue("250");
    expect(amount(250)).toHaveAttribute("aria-pressed", "true");
    expect(amount(50)).toHaveAttribute("aria-pressed", "false");
    fireEvent.change(input(), { target: { value: "37" } });
    expect(screen.getByTestId("buy-tokens")).toHaveTextContent(
      "37 GRID for $2.96, enough for 74 minutes of an iPhone build, or at least as long for a phone in your browser.",
    );

    // The answer is lost once. The second press is the same order, the third a new one.
    post.mockRejectedValueOnce(new Error("Failed to fetch")).mockResolvedValue(waiting());
    fireEvent.click(await button());
    expect(await screen.findByText(/There is no answer right now/)).toBeInTheDocument();
    expect(go).not.toHaveBeenCalled();
    fireEvent.click(await button());
    await waitFor(() => expect(go).toHaveBeenCalledWith(PAY));
    expect(input()).toHaveValue("");
    fireEvent.change(input(), { target: { value: "37" } });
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

  it.each([
    ["has bought", [top("added", { added: String(50 * GRID) })]],
    ["buys for the first time", []],
  ])("offers four amounts with their price, suggests one and chooses none for somebody who %s", async (_, before) => {
    topups.mockResolvedValue(shop(before));
    render(<Billing />);
    expect(await button()).toHaveTextContent(/^Pay$/);
    expect(input()).toHaveValue("");
    const offered = screen.getAllByRole("button", { name: /GRID \$/ });
    expect(offered.map((b) => b.textContent)).toEqual([
      "50 GRID $4.00",
      "100 GRID $8.00",
      "250 GRID $20.00, suggested",
      "500 GRID $40.00",
    ]);
    for (const b of offered) expect(b).toHaveAttribute("aria-pressed", "false");
    expect(mistake()).toHaveTextContent(/^$/);
    fireEvent.click(await button());
    expect(mistake()).toHaveTextContent("Write how many GRID you want, from 10 GRID to 1,000 GRID.");
    expect(input()).toHaveFocus();
    expect(post).not.toHaveBeenCalled();
  });

  it("sends one order when somebody presses twice", async () => {
    topups.mockResolvedValue(shop());
    post.mockReturnValue(new Promise(() => {}));
    render(<Billing />);
    const b = await button();
    fireEvent.click(amount(50));
    fireEvent.click(b);
    fireEvent.click(b);
    expect(post).toHaveBeenCalledTimes(1);
    expect(b).toHaveTextContent("One moment");
  });

  it("sends nothing that is no whole number from 10 to 1,000, and says what is wrong", async () => {
    topups.mockResolvedValue(shop());
    render(<Billing />);
    await button();
    for (const [value, says] of [
      ["", "Write how many GRID you want, from 10 GRID to 1,000 GRID."],
      ["0", "The least is 10 GRID."],
      ["9", "The least is 10 GRID."],
      ["1001", "The most at a time is 1,000 GRID."],
      ["10.5", "Write a whole number, like 50."],
      ["1,5", "Write a whole number, like 50."],
      ["-10", "Write a whole number, like 50."],
      ["1e2", "Write a whole number, like 50."],
      ["fifty", "Write a whole number, like 50."],
    ] as const) {
      fireEvent.change(input(), { target: { value } });
      expect(screen.queryByText(/enough for/i, { selector: "#tokens-sum" }), value).toBeNull();
      fireEvent.click(await button());
      expect(mistake(), value).toHaveTextContent(says);
      expect(input()).toHaveAttribute("aria-invalid", "true");
      expect(input()).toHaveFocus();
    }
    expect(post).not.toHaveBeenCalled();
  });

  it("names a wrong number while it is written, but not at the first key", async () => {
    vi.useFakeTimers();
    topups.mockResolvedValue(shop());
    render(<Billing />);
    await passes(0);
    fireEvent.change(input(), { target: { value: "5" } });
    expect(mistake()).toBeEmptyDOMElement(); // perhaps it becomes 500
    fireEvent.change(input(), { target: { value: "5000" } });
    await passes(700);
    expect(mistake()).toHaveTextContent("The most at a time is 1,000 GRID.");
    expect(input()).toHaveAttribute("aria-invalid", "true");
    fireEvent.change(input(), { target: { value: "500" } });
    expect(mistake()).toBeEmptyDOMElement();
    expect(input()).toHaveAttribute("aria-invalid", "false");
    fireEvent.change(input(), { target: { value: "" } });
    await passes(700);
    expect(mistake()).toBeEmptyDOMElement(); // he has emptied it to write another one
  });

  it("takes a number as people write it", async () => {
    topups.mockResolvedValue(shop());
    render(<Billing />);
    await button();
    for (const [value, price] of [
      ["10", "$0.80"],
      ["1000", "$80.00"],
      ["1,000", "$80.00"],
      ["1 000", "$80.00"],
      ["1\u00a0000", "$80.00"],
      [" 25 ", "$2.00"],
      ["0010", "$0.80"],
    ] as const) {
      fireEvent.change(input(), { target: { value } });
      expect(await button(), value).toHaveTextContent(`Pay ${price}`);
      expect(mistake()).toBeEmptyDOMElement();
    }
    fireEvent.change(input(), { target: { value: "1,000" } });
    post.mockResolvedValue(waiting());
    fireEvent.click(await button());
    await waitFor(() => expect(post).toHaveBeenCalledWith(expect.any(String), expect.objectContaining({ units: 1000 })));
  });

  it("says before the press whether real money moves, and what the page of Ping will say", async () => {
    topups.mockResolvedValue({ ...shop(), test: true });
    const { unmount } = render(<Billing />);
    await button();
    expect(screen.getByTestId("only-a-test")).toHaveTextContent("This is a test: no real money moves.");
    expect(screen.getByTestId("buy-tokens")).toHaveTextContent(`Ping's page will say: ${LABEL}.`);
    expect(screen.getByTestId("sign")).toHaveTextContent(LABEL);
    unmount();

    topups.mockResolvedValue(shop());
    render(<Billing />);
    await button();
    expect(screen.queryByTestId("only-a-test")).toBeNull();
    expect(screen.queryByText(/no real money/)).toBeNull();
  });

  it("says why there is no order, nothing opens, and the next press is a new one", async () => {
    topups.mockResolvedValue(shop());
    render(<Billing />);
    await button();
    fireEvent.click(amount(50));
    const no = "Buying tokens is not possible right now. Nothing was charged, and we know about it.";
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
    expect(await screen.findByTestId("top-up")).toHaveTextContent("We look at it");
    expect(go).not.toHaveBeenCalled();
    const ids = post.mock.calls.map(([, body]) => body.id);
    expect(new Set(ids.slice(0, 3)).size).toBe(3); // a refusal ends the order
    expect(ids[3]).toBe(ids[2]); // no answer does not
    expect(ids[4]).not.toBe(ids[3]); // that number belongs to another one
  });

  it("tells every state once, the open ones first, also where nothing is sold any more", async () => {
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
          top("added", { id: "part", added: String(30 * GRID), taken_back: String(20 * GRID) }),
          top("taken_back", { taken_back: String(50 * GRID) }),
          top("added", { id: "twice", added: String(100 * GRID), twice: true }),
          top("added", { id: "late", added: String(50 * GRID), late: true, test: true }),
        ],
        false,
      ),
    );
    render(<Billing />);
    const rows = await screen.findAllByTestId("top-up");
    const said: [string, string][] = [
      ["Not paid yet", "The time to pay is over. If you have paid just before, the tokens come by themselves."],
      ["Being confirmed", "Please do not pay for it again."],
      ["We look at it", "Please do not pay again. If it takes long, write to us with the number id of the one that is help."],
      ["We look at it", "Another amount than the price has arrived."],
      ["We look at it", "Your money is not lost."],
      ["In your balance", "50.5 GRID were added to your balance."],
      ["Not paid in time", "If you have paid this one after all, do not pay again: the tokens come by themselves."],
      ["Closed", "write to us with the number id of the one that is closed"],
      ["In your balance", "30 GRID were added to your balance. 20 GRID were taken out again, for you got that money back."],
      ["Taken back", "You got your money back, so 50 GRID were taken out of your balance."],
      ["In your balance", "100 GRID were added to your balance. You have paid more than once, so you have got the tokens for each payment."],
      ["In your balance", "Your payment came after its time, and it counts all the same. It was a test payment: nobody was charged."],
    ];
    expect(rows).toHaveLength(said.length); // the newest one stands above, and a cancelled one was nothing
    rows.forEach((row, i) => {
      expect(row).toHaveTextContent("50 GRID for $4.00");
      for (const text of said[i]!) expect(row, String(i)).toHaveTextContent(text);
    });
    for (const word of ["taken out", "more than once", "test payment", "after its time"]) {
      expect(rows[5]).not.toHaveTextContent(word);
    }
    expect(panel()).toHaveAttribute("data-state", "waiting");
    expect(screen.getByRole("link", { name: "Continue to the payment" })).toHaveAttribute("href", PAY);
    expect(screen.getAllByRole("button").map((b) => b.textContent)).toEqual(["Cancel this order"]);
    expect(screen.getAllByRole("progressbar")).toHaveLength(1);
  });

  it("shows a purchase once, and older ones when they are asked for", async () => {
    balance.mockResolvedValue({
      available: String(50 * GRID),
      reserved: "0",
      frozen: false,
      price_per_minute: String(GRID / 2),
      low: false,
      lines: [{ id: "l1", kind: "topup", amount: String(50 * GRID), at: "2026-12-25T11:00:00Z", topup: "bought" }],
    });
    const old = Array.from({ length: 12 }, (_, i) => top("expired", { id: `old ${i}` }));
    topups.mockResolvedValue(shop([top("added", { id: "bought", added: String(50 * GRID), receipt: PAY }), ...old]));
    render(<Billing />);
    expect(await screen.findByTestId("line")).toHaveTextContent("Tokens bought for $4.00");
    const receipt = await screen.findByRole("link", { name: /^Receipt for 50 GRID, .*2026.*, opens in a new tab$/ });
    expect(receipt).toHaveAttribute("href", PAY);
    expect(receipt).toHaveAttribute("rel", "noopener noreferrer");
    await waitFor(() => expect(screen.getAllByTestId("top-up")).toHaveLength(9));
    expect(screen.queryByText("In your balance", { selector: "strong" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Show older ones" }));
    expect(screen.getAllByTestId("top-up")).toHaveLength(12);
    expect(screen.queryByRole("button", { name: "Show older ones" })).toBeNull();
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
    expect(panel()).toHaveTextContent("Your payment is being confirmed");
    expect(screen.queryByText(/cannot be read right now/)).toBeNull();
    const before = balance.mock.calls.length;
    await passes(9_000);
    expect(panel()).toBeNull(); // he did not come back from the page of Ping here
    expect(screen.getByTestId("top-up")).toHaveTextContent("In your balance");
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
      const text = screen.queryByTestId("buy-tokens")?.textContent ?? "";
      const buttons = screen.queryAllByRole("button").length;
      unmount();
      return { text, buttons };
    };
    away();
    expect((await look()).text).toBe("");

    for (const before of [shop(), shop([], false, true), shop([top("added")], false)]) {
      window.localStorage.clear();
      topups.mockResolvedValue(before);
      await look();
      away();
      expect(await look()).toEqual({ text: expect.stringContaining("cannot be read right now"), buttons: 0 });
    }
    topups.mockResolvedValue(shop([], false)); // it is not sold any more
    await look();
    away();
    expect((await look()).text).toBe("");

    vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
      throw new Error("not in this window");
    });
    expect((await look()).text).toContain("cannot be read right now");
  });

  it("says that nothing can be bought while our connection is broken", async () => {
    topups.mockResolvedValue(shop([top("waiting")], false, true));
    render(<Billing />);
    expect(await screen.findByText(/Tokens cannot be bought right now/)).toHaveTextContent("is not lost");
    expect(panel()).toHaveTextContent("Not paid yet");
    expect(panel()).toHaveTextContent("The time to pay is over.");
    expect(screen.queryByRole("button")).toBeNull();
    expect(screen.getAllByRole("link").map((a) => a.textContent)).toEqual(["Open a phone"]);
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
    expect(screen.queryByText(/is being confirmed/)).toBeNull();
    expect(screen.queryByText(/were added/)).toBeNull();

    await passes(4_000);
    expect(card().getByRole("heading")).toHaveTextContent("Your payment is being confirmed");
    expect(screen.getByTestId("returned")).toHaveAttribute("data-state", "checking");
    expect(card().queryByRole("link")).toBeNull(); // nobody shall pay for it a second time
    expect(card().queryByRole("button")).toBeNull();
    const first = Number(steps().getAttribute("aria-valuenow"));
    expect(first).toBeGreaterThanOrEqual(33);
    await passes(3_000);
    expect(Number(steps().getAttribute("aria-valuenow"))).toBeGreaterThan(first);

    await passes(1_000);
    expect(card().getByRole("heading")).toHaveTextContent("50 GRID were added. You have 100 GRID.");
    expect(screen.getByTestId("returned")).toHaveTextContent(
      "That is enough for 200 minutes of an iPhone build, or at least as long for a phone in your browser.",
    );
    expect(card().getByRole("link", { name: "Open a phone" })).toHaveAttribute(
      "href",
      `/phones?workspace=${WORKSPACE}`,
    );
    expect(steps()).toHaveAttribute("aria-valuenow", "100");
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
    expect(card.getByText(/We have no payment for 50 GRID for \$4\.00 yet/)).toBeInTheDocument();
    expect(card.queryByRole("progressbar", { name: "From your order to your balance" })).toBeNull();
    expect(screen.queryByText(/being confirmed|were added|takes longer/)).toBeNull();

    // He pays the same one after all: one payment, one credit.
    topups.mockResolvedValue(shop([top("added", { id: OWN, added: String(50 * GRID) })]));
    await passes(60_000);
    expect(card.getByRole("heading")).toHaveTextContent("50 GRID were added. You have 100 GRID.");
    expect(screen.queryByTestId("top-up")).toBeNull();
    expect(post).not.toHaveBeenCalled();
  });

  it("says after a minute that a confirmation takes long, and never that it is there", async () => {
    vi.useFakeTimers();
    address = `topup=${OWN}`;
    topups.mockResolvedValue(shop([top("checking", { id: OWN })]));
    render(<Billing />);
    await passes(0);
    expect(panel()).toHaveTextContent("This page changes by itself.");
    await passes(120_000);
    expect(panel()).toHaveTextContent("It takes longer than usual. Your tokens come by themselves");
    expect(Number(steps().getAttribute("aria-valuenow"))).toBeLessThan(100);
  });

  it("leaves the message of an older order when a new one is open", async () => {
    address = `topup=${OWN}`;
    const other = "55555555-5555-4555-8555-555555555555";
    topups.mockResolvedValue(shop([waiting({ id: other }), top("added", { id: OWN, added: String(50 * GRID) })]));
    render(<Billing />);
    expect(await screen.findByTestId("returned")).toHaveTextContent("Not paid yet");
    expect(screen.queryByText(/50 GRID were added\. You have/)).toBeNull();
    expect(screen.getAllByTestId("top-up")).toHaveLength(1);
  });

  it("tells every other end with its next step", async () => {
    address = `topup=${OWN.toUpperCase()}`;
    for (const [state, title, text] of [
      ["expired", "Not paid in time", "You can buy again."],
      ["help", "We look at it", "Please do not pay again."],
      ["taken_back", "Taken back", "You got your money back"],
      ["closed", "Closed", `write to us with the number ${OWN}`],
    ]) {
      topups.mockResolvedValue(shop([top(state!, { id: OWN })]));
      const { unmount } = render(<Billing />);
      const card = await screen.findByTestId("returned");
      expect(card).toHaveTextContent(`50 GRID: ${title}`);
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
      await screen.findByTestId("top-up");
      expect(screen.queryByTestId("returned"), id).toBeNull();
      expect(container.textContent).not.toContain(id || "being confirmed");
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
    expect(stood).toEqual(["100 GRID, waiting", "150 GRID, no open order"]);
    expect(way()).toBeNull();
    expect(screen.getAllByTestId("line")).toHaveLength(1);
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
    expect(panel()).toHaveTextContent("50 GRID were added. You have 150 GRID.");
    await list.comes(shop([{ ...added(), test: true }]));
    await passes(0);
    expect(panel()).toHaveTextContent("50 GRID were added. You have 150 GRID.");
    expect(panel()).toHaveTextContent("It was a test payment");
    expect(stood).toEqual(["100 GRID, waiting", "150 GRID, added"]);
  });

  it("is not called added before the balance has its tokens, and nobody can pay it again meanwhile", async () => {
    const stood = await begins();
    const money = late();
    balance.mockReturnValue(money.answer);
    topups.mockResolvedValue(shop([added()]));
    await passes(6_000);
    expect(panel()).toHaveTextContent("Your payment is being confirmed");
    expect(way()).toBeNull();
    await money.comes(books(150, [LINE]));
    expect(stood).toEqual(["100 GRID, waiting", "100 GRID, checking", "150 GRID, no open order"]);
  });

  it("is called added when the balance cannot be read", async () => {
    address = `topup=${OWN}`;
    await begins();
    balance.mockRejectedValue(new ApiError(503, "unavailable", ""));
    topups.mockResolvedValue(shop([added()]));
    await passes(6_000);
    expect(panel()).toHaveTextContent("50 GRID were added.");
    expect(panel()).not.toHaveTextContent("You have");
    expect(screen.getByText(/These numbers are not the newest/)).toBeInTheDocument();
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
    expect(screen.getByTestId("top-up")).toHaveTextContent("In your balance");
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
    expect(panel()).toHaveTextContent("please do not pay again");
    await list.comes(shop([waiting()]));
    expect(way()).toHaveAttribute("href", PAY);
    expect(way()).toHaveAttribute("aria-disabled", "false");
    expect(panel()).toHaveTextContent("We have no payment for 50 GRID for $4.00 yet.");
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
    expect(within(panel()!).getByRole("status")).toHaveTextContent("We have no payment for 50 GRID for $4.00 yet.");
    // The older one is paid: its message had not come.
    await its.comes(shop([waiting(), top("checking", { id: "older" })]));
    expect(ways()).toEqual([PAY]);
    expect(below()).toHaveTextContent("Being confirmed");
  });

  it("is not added beside the balance of before, when that is read first", async () => {
    address = `topup=${OWN}`;
    vi.useFakeTimers();
    const [list, money] = [late(), late()];
    topups.mockReturnValue(list.answer);
    balance.mockResolvedValueOnce(books(100)).mockReturnValue(money.answer);
    render(<Billing />);
    await passes(0);
    expect(screen.getByTestId("available")).toHaveTextContent("100 GRID");
    await list.comes(shop([added()]));
    expect(panel()).toHaveTextContent("Your payment is being confirmed");
    await money.comes(books(150, [LINE]));
    expect(panel()).toHaveTextContent("50 GRID were added. You have 150 GRID.");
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
    const notice = screen.getByText("The order is cancelled. Nothing was charged.");
    expect(notice).toHaveFocus();
    expect(panel()).toBeNull();
    expect(screen.queryByTestId("top-up")).toBeNull();

    topups.mockResolvedValue(shop([top("added", { id: OWN, added: String(50 * GRID), late: true })]));
    await act(async () => void document.dispatchEvent(new Event("visibilitychange")));
    await passes(0);
    expect(panel()).toHaveTextContent("50 GRID were added. You have 100 GRID.");
    expect(panel()).toHaveTextContent("Your payment came after its time, and it counts all the same.");
    expect(screen.queryByText(/The order is cancelled/)).toBeNull();
  });

  it("does not go when somebody is just paying it", async () => {
    topups.mockResolvedValueOnce(shop([waiting()])).mockResolvedValue(shop([top("checking", { id: OWN })]));
    post.mockResolvedValue({ canceled: false });
    render(<Billing />);
    await cancel();
    expect(await screen.findByText("Your payment is being confirmed")).toBeInTheDocument();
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
    expect(screen.queryByTestId("top-up")).toBeNull();
  });
});
