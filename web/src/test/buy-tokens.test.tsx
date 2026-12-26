/**
 * Buying tokens on /customer/billing. What the person sees comes from our own service alone,
 * on every load of the page, and never from the address he comes back to.
 */
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Billing } from "@/app/customer/billing/billing";
import * as api from "@/lib/api";
import { ApiError, type ApiClient } from "@/lib/api";

const WORKSPACE = "22222222-2222-4222-8222-222222222222";
const OWN = "44444444-4444-4444-8444-444444444444";
let chosen: string | null = WORKSPACE;
let address = "";
vi.mock("@/lib/use-workspace", () => ({ useWorkspace: () => ({ id: chosen, error: null, all: [] }) }));
vi.mock("next/navigation", () => ({
  useSearchParams: () => new URLSearchParams(address),
  usePathname: () => "/customer/billing",
}));

const topups = vi.fn();
const balance = vi.fn();
const post = vi.fn();
const go = vi.fn();
const now = "2026-12-25T10:00:00Z";
const PAY = "https://pay.example.com/p1";
const GRID = 1_000_000_000;

const shop = (list: object[] = [], sells = true, broken = false) => ({
  sells,
  broken,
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
    if (path.includes("/customer/credit")) return Promise.reject(new ApiError(503, "unavailable", "no answer"));
    return path.includes("/billing/balance") ? balance(path) : topups(path);
  };
  vi.spyOn(api, "browserApi").mockReturnValue({ get, post } as unknown as ApiClient);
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
    expect(await button()).toHaveTextContent("Pay $4.00");
    fireEvent.click(screen.getByRole("button", { name: "200 GRID" }));
    expect(await button()).toHaveTextContent("Pay $16.00");
    expect(screen.getByRole("button", { name: "200 GRID" })).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByRole("button", { name: "50 GRID" })).toHaveAttribute("aria-pressed", "false");
    fireEvent.change(input(), { target: { value: "37" } });
    expect(screen.getByTestId("buy-tokens")).toHaveTextContent("37 GRID for $2.96, enough for 74 minutes of iPhone builds.");

    // The answer is lost once. The second press is the same order, the third a new one.
    post.mockRejectedValueOnce(new Error("Failed to fetch")).mockResolvedValue(waiting());
    fireEvent.click(await button());
    expect(await screen.findByText(/There is no answer right now/)).toBeInTheDocument();
    expect(go).not.toHaveBeenCalled();
    fireEvent.click(await button());
    await waitFor(() => expect(go).toHaveBeenCalledWith(PAY));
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

  it("sends one order when somebody presses twice", async () => {
    topups.mockResolvedValue(shop());
    post.mockReturnValue(new Promise(() => {}));
    render(<Billing />);
    const b = await button();
    fireEvent.click(b);
    fireEvent.click(b);
    expect(post).toHaveBeenCalledTimes(1);
    expect(b).toHaveTextContent("One moment");
  });

  it("sends nothing that is no whole number from 10 to 1,000", async () => {
    topups.mockResolvedValue(shop());
    render(<Billing />);
    await button();
    for (const value of ["", "0", "9", "1001", "10.5", "-10", "1e2"]) {
      fireEvent.change(input(), { target: { value } });
      expect(screen.queryByText(/enough for/i, { selector: "#tokens-sum" }), value).toBeNull();
      fireEvent.click(await button());
      expect(screen.getByRole("alert"), value).toHaveTextContent("Choose a whole number, from 10 GRID to 1,000 GRID.");
      expect(input()).toHaveAttribute("aria-invalid", "true");
    }
    expect(post).not.toHaveBeenCalled();
    for (const value of ["10", "1000"]) {
      fireEvent.change(input(), { target: { value } });
      expect(screen.getByRole("alert")).toBeEmptyDOMElement();
      expect(input()).toHaveAttribute("aria-invalid", "false");
    }
  });

  it("says why there is no order, nothing opens, and the next press is a new one", async () => {
    topups.mockResolvedValue(shop());
    render(<Billing />);
    await button();
    const no = "Buying tokens is not possible right now. Nothing was charged, and we know about it.";
    for (const [error, text] of [
      [new ApiError(409, "not_possible", no), no],
      [new ApiError(409, "too_many_topups", "too many payments are not finished"), "too many payments are not finished."],
      [new ApiError(503, "billing_unavailable", "x"), "There is no answer right now. Nothing was charged."],
      [new ApiError(409, "other_content", "x"), "has arrived after all"],
    ] as const) {
      post.mockRejectedValueOnce(error);
      fireEvent.click(await button());
      await waitFor(() => expect(screen.getByRole("alert")).toHaveTextContent(text));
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

  it("tells every state, also where nothing is sold any more", async () => {
    topups.mockResolvedValue(
      shop(
        [
          waiting(),
          top("waiting"),
          top("checking"),
          top("added", { added: "50500000000" }),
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
      ["Not paid yet", "Nothing was charged so far."],
      ["Not paid yet", "The time to pay is over. If you have paid just before, the tokens come by themselves."],
      ["Being confirmed", "Please do not pay for it again."],
      ["In your balance", "50.5 GRID were added to your balance."],
      ["Not paid in time", "If you have paid this one after all, do not pay again: the tokens come by themselves."],
      ["Given up", "Nothing was charged. You can buy again above."],
      ["We look at it", "Please do not pay again. If it takes long, write to us with the number id of the one that is help."],
      ["We look at it", "Another amount than the price has arrived."],
      ["Closed", "write to us with the number id of the one that is closed"],
      ["We look at it", "Your money is not lost."],
      ["In your balance", "30 GRID were added to your balance. 20 GRID were taken out again, for you got that money back."],
      ["Taken back", "You got your money back, so 50 GRID were taken out of your balance."],
      ["In your balance", "100 GRID were added to your balance. You have paid more than once, so you have got the tokens for each payment."],
      ["In your balance", "Your payment came after its time, and it counts all the same. It was a test payment: nobody was charged."],
    ];
    expect(rows).toHaveLength(said.length);
    rows.forEach((row, i) => {
      expect(row).toHaveTextContent("50 GRID for $4.00");
      for (const text of said[i]!) expect(row, String(i)).toHaveTextContent(text);
    });
    for (const word of ["taken out", "more than once", "test payment", "after its time"]) {
      expect(rows[3]).not.toHaveTextContent(word);
    }
    expect(screen.getByRole("link", { name: "Continue to the payment" })).toHaveAttribute("href", PAY);
    expect(screen.getAllByRole("link")).toHaveLength(1);
    expect(screen.queryByRole("button")).toBeNull();
    expect(screen.getAllByRole("progressbar", { name: "Time left to pay" })).toHaveLength(1);
  });

  it("asks again while a payment is on its way, and no longer", async () => {
    vi.useFakeTimers();
    topups
      .mockResolvedValueOnce(shop([waiting()]))
      .mockRejectedValueOnce(new ApiError(503, "billing_unavailable", "x"))
      .mockResolvedValueOnce(shop([top("checking")]))
      .mockResolvedValue(shop([top("added", { added: String(50 * GRID) })]));
    render(<Billing />);
    await passes(0);
    const row = () => screen.getByTestId("top-up");
    expect(row()).toHaveTextContent("Not paid yet");
    await passes(6_000);
    expect(screen.getByText(/Your purchases cannot be read right now/)).toBeInTheDocument();
    expect(row()).toHaveTextContent("Not paid yet");
    await passes(8_000);
    expect(row()).toHaveTextContent("Being confirmed");
    expect(screen.queryByText(/cannot be read right now/)).toBeNull();
    const before = balance.mock.calls.length;
    await passes(9_000);
    expect(row()).toHaveTextContent("In your balance");
    expect(balance.mock.calls.length).toBeGreaterThan(before); // at once, not at its own next time
    await passes(600_000);
    expect(topups).toHaveBeenCalledTimes(4);

    // Somebody comes back to this tab.
    await act(async () => void document.dispatchEvent(new Event("visibilitychange")));
    expect(topups).toHaveBeenCalledTimes(5);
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
    expect(screen.getByTestId("top-up")).toHaveTextContent("Not paid yet");
    expect(screen.queryByRole("button")).toBeNull();
    expect(screen.queryByRole("link")).toBeNull();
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
    expect(card().getByRole("heading")).toHaveTextContent("Your payment is being confirmed");
    expect(steps()).toHaveAttribute("aria-valuenow", "33");
    expect(screen.queryByText(/50 GRID are in your balance/)).toBeNull();

    await passes(4_000);
    expect(screen.getByTestId("returned")).toHaveAttribute("data-state", "checking");
    expect(card().queryByRole("link")).toBeNull(); // nobody shall pay for it a second time
    expect(Number(steps().getAttribute("aria-valuenow"))).toBeGreaterThan(33);

    await passes(4_000);
    expect(card().getByRole("heading")).toHaveTextContent("50 GRID are in your balance");
    expect(steps()).toHaveAttribute("aria-valuenow", "100");
    expect(sent()).toEqual([OWN, OWN, OWN]);
    await passes(600_000);
    expect(topups).toHaveBeenCalledTimes(3);
  });

  it("does not call a payment finished that has failed: it is still open", async () => {
    vi.useFakeTimers();
    address = `workspace=${WORKSPACE}&topup=${OWN}`;
    topups.mockResolvedValue(shop([waiting()]));
    render(<Billing />);
    await passes(0);
    await passes(120_000);
    const card = within(screen.getByTestId("returned"));
    expect(card.getByRole("heading")).toHaveTextContent("Your payment is being confirmed");
    expect(card.getByRole("link", { name: "Continue to the payment" })).toHaveAttribute("href", PAY);
    expect(card.getByText(/You have not paid yet, or it did not work/)).toHaveTextContent("It stays open until");
    expect(card.getByText(/It takes longer than usual/)).toBeInTheDocument();
    expect(Number(steps().getAttribute("aria-valuenow"))).toBeLessThan(100);
    expect(screen.queryByText(/are in your balance/)).toBeNull();

    // He pays the same one after all: one payment, one credit.
    topups.mockResolvedValue(shop([top("added", { id: OWN, added: String(50 * GRID) })]));
    await passes(60_000);
    expect(card.getByRole("heading")).toHaveTextContent("50 GRID are in your balance");
    expect(screen.getAllByTestId("top-up")).toHaveLength(1);
    expect(post).not.toHaveBeenCalled();
  });

  it("tells every other end with its next step", async () => {
    address = `topup=${OWN.toUpperCase()}`;
    for (const [state, title, text] of [
      ["expired", "Not paid in time", "You can buy again above."],
      ["given_up", "Given up", "Nothing was charged."],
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
