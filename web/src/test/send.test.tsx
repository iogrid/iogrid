/**
 * Sending tokens from the balance to one's own wallet, on /customer/billing. It is money, so the
 * page sends nothing twice, says nothing that it does not know, and names the wallet that it showed.
 */
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ApiError } from "@/lib/api";
import type { OwnerWallet, Send, Sending } from "@/lib/types";

const PATH = "/api/v1/customer/billing/sends";
const WORKSPACE = "22222222-2222-4222-8222-222222222222";
const HIS = "7cVfgArCheMR6Cs4t6vz5rfnqd56vZq4ndaBrY5xhcpb";
const SIGNATURE = "5h6xBEauJ3PK6SWCZ1PGjBvj8vDdWG3KpwATGy1ARAXFSDwt8GFXM7W5Ncn16wmqokgpiKRLuS83KUxyZyv2sUYv";
const GRID = 1_000_000_000n;
const grid = (n: number) => String((BigInt(n * 1000) * GRID) / 1000n);

const { get, post, moved } = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn(), moved: vi.fn() }));
vi.mock("next-auth/react", () => ({ signOut: vi.fn() }));
vi.mock("@/lib/api", async (original) => ({
  ...(await original<typeof import("@/lib/api")>()),
  browserApi: () => ({ get, post }),
}));

import { History } from "@/app/customer/billing/history";
import { Wallet } from "@/app/customer/billing/wallet";

const mine = (more: object = {}): OwnerWallet => ({
  network: "devnet",
  connects_ping: true,
  wallet: { id: "7", address: HIS, set_at: "2026-12-26T06:00:00Z", usable_at: "2026-12-26T06:10:00Z", usable: true, ping: true, ...more },
});
const sent = (more: Partial<Send> = {}): Send => ({
  id: "s-1",
  amount: grid(25),
  ends_in: "hcpb",
  state: "on_its_way",
  at: new Date().toISOString(),
  ...more,
});
const can = (more: Partial<Sending> = {}): Sending => ({
  offered: true,
  least: grid(1),
  most: grid(100),
  waits: "0",
  today: grid(5000),
  ...more,
});

let now: Sending;
const later = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));
const button = (name: string | RegExp) => screen.getByRole("button", { name });
const press = async (name: string | RegExp) => {
  fireEvent.click(button(name));
  await later(0);
};
const field = () => screen.getByRole("textbox");
const write = (value: string) => fireEvent.change(field(), { target: { value } });
const page = (wallet = mine(), person = "ada") => <Wallet mine={wallet} set={() => {}} workspace={WORKSPACE} person={person} available={grid(100)} moved={moved} />;
const show = async (wallet = mine()) => {
  const shown = render(page(wallet));
  await later(0);
  return shown;
};
/** He opens the form and presses, and no answer comes. */
const lost = async () => {
  await press("Send GRID to my wallet");
  write("25");
  post.mockRejectedValueOnce(new TypeError("Failed to fetch"));
  await press("Send 25 GRID");
};
const orders = () => post.mock.calls.map(([, body]) => body as { id: string; amount: string; wallet: string });

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  for (const mock of [get, post, moved]) mock.mockReset();
  sessionStorage.clear();
  now = can();
  get.mockImplementation(async () => now);
  post.mockImplementation(async () => {
    now = can({ most: grid(75), last: sent() });
    return sent();
  });
});
afterEach(() => vi.useRealTimers());

describe("sending GRID to one's own wallet", () => {
  it("sends once what he wrote, to the wallet that the page shows, and tells how it ends", async () => {
    await show();
    expect(get).toHaveBeenCalledWith(`${PATH}?workspace_id=${WORKSPACE}`);
    await press("Send GRID to my wallet");
    expect(screen.getByRole("heading", { name: "Send GRID to your wallet that ends in hcpb" })).toBeVisible();
    expect(field()).toHaveFocus();
    expect(field()).toHaveAccessibleName("How many GRID? You can send up to 100 GRID.");
    write("25");
    fireEvent.click(button("Send 25 GRID"));
    fireEvent.click(button("One moment…"));
    await later(0);
    expect(post.mock.calls).toEqual([
      [PATH, { id: expect.stringMatching(/^[0-9a-f-]{36}$/), workspace_id: WORKSPACE, amount: grid(25), wallet: "7" }],
    ]);

    const news = screen.getByText(/on the way to your wallet that ends in hcpb/);
    expect(news.closest("[role=status]")).toHaveFocus();
    expect(screen.queryByRole("button", { name: /^Send/ })).toBeNull(); // one at a time
    expect(moved).toHaveBeenCalledTimes(1);

    now = can({ most: grid(75), last: sent({ state: "arrived", signature: SIGNATURE }) });
    await later(40_000);
    expect(screen.getByText(/arrived in your wallet that ends in hcpb\./)).toHaveTextContent("25 GRID arrived in your wallet that ends in hcpb.");
    expect(screen.getByText(/^Your wallet app may not list this test token yet/)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: /^See the transfer/ })).toHaveAttribute(
      "href",
      `https://explorer.solana.com/tx/${SIGNATURE}?cluster=devnet`,
    );
    expect(button("Send GRID to my wallet")).toBeVisible();
    expect(moved).toHaveBeenCalledTimes(2);
    const looks = get.mock.calls.length;
    await later(120_000);
    expect(get).toHaveBeenCalledTimes(looks); // nothing is on its way, nobody asks
  });

  it("is the same transfer when the answer was lost, and another one with another amount", async () => {
    await show();
    await press("Send GRID to my wallet");
    write("25");
    post.mockRejectedValueOnce(new TypeError("Failed to fetch"));
    await press("Send 25 GRID");
    expect(screen.getByText("There is no answer right now. Press the button once more: it is sent only once.")).toBeVisible();
    post.mockRejectedValueOnce(new ApiError(502, "bff_unreachable", ""));
    await press("Send 25 GRID");
    write("30");
    post.mockRejectedValueOnce(new ApiError(409, "send_open", ""));
    await press("Send 30 GRID");
    expect(screen.getByText(/^Something is on its way to your wallet already\./)).toBeVisible();
    await press("Send 30 GRID");
    const [first, again, other, next] = orders();
    expect(again!.id).toBe(first!.id);
    expect(other!.id).not.toBe(first!.id);
    expect(next!.id).not.toBe(other!.id); // a refusal is a definite answer
  });

  it.each([
    [429, "rate_limited", "That did not work. Please try again in a moment."],
    [401, "unauthenticated", "That did not work. Please try again in a moment."],
    [404, "not_offered", "That did not work. Please try again in a moment."],
    [403, "owner_only", "Only the owner of this workspace can send its GRID to a wallet."],
  ])("stays the same transfer when something on the way refuses the next press: %i %s", async (status, code, says) => {
    await show();
    await lost();
    post.mockRejectedValueOnce(new ApiError(status, code, ""));
    await press("Send 25 GRID");
    expect(screen.getByText(says)).toBeVisible();
    expect(screen.queryByText(/nothing was sent/i)).toBeNull(); // nobody knows that
    await press("Send 25 GRID");
    const [first, second, third] = orders();
    expect([second!.id, third!.id]).toEqual([first!.id, first!.id]);
    expect(screen.getByText(/on the way to your wallet/)).toBeVisible();
  });

  it("stays the same transfer when he closes the form, or tries another amount in between", async () => {
    await show();
    await lost();
    await press("Cancel");
    const looks = get.mock.calls.length;
    await later(20_000);
    expect(get.mock.calls.length).toBeGreaterThan(looks + 2); // it may still arrive there
    await later(300_000);
    const all = get.mock.calls.length;
    await later(300_000);
    expect(get).toHaveBeenCalledTimes(all); // it did not, and he can press again

    await lost();
    write("30");
    post.mockRejectedValueOnce(new ApiError(409, "tokens_too_new", ""));
    await press("Send 30 GRID");
    write("25");
    await press("Send 25 GRID");
    const [first, second, other, third] = orders();
    expect([second!.id, third!.id]).toEqual([first!.id, first!.id]);
    expect(other!.id).not.toBe(first!.id);
  });

  it.each([
    ["on_its_way", /on the way to your wallet that ends in hcpb\. That takes a minute or two\./],
    ["arrived", /arrived in your wallet that ends in hcpb\./],
    ["came_back", /did not arrive and went back to your balance\./],
  ] as const)("finds by itself what arrived without an answer: %s", async (state, says) => {
    await show();
    post.mockImplementationOnce(async (_, { id }) => {
      now = can({ most: grid(75), last: sent({ id, state }) });
      throw new TypeError("Failed to fetch");
    });
    await press("Send GRID to my wallet");
    write("25");
    await press("Send 25 GRID");
    expect(screen.getByText(says).closest("[role=status]")).toHaveFocus();
    expect(screen.queryByRole("textbox")).toBeNull(); // no second press without a thought
    expect(screen.queryByText(/Press the button once more/)).toBeNull();
    expect(moved).toHaveBeenCalled();
    if (state === "on_its_way") return;
    // He has heard of that one, so this is another.
    await press("Send GRID to my wallet");
    write("25");
    await press("Send 25 GRID");
    const [first, next] = orders();
    expect(next!.id).not.toBe(first!.id);
  });

  it("does not speak of a minute or two when it has taken longer", async () => {
    now = can({ last: sent({ at: new Date(Date.now() - 6 * 60_000).toISOString() }) });
    await show();
    expect(screen.getByText(/on the way to your wallet/)).toHaveTextContent(
      "25 GRID on the way to your wallet that ends in hcpb. It takes longer than usual. Nothing is lost: it arrives, or it goes back to your balance.",
    );
  });

  it("sends all of it to the last digit, and takes no comma for a point", async () => {
    now = can({ most: "1000500000001" });
    await show();
    await press("Send GRID to my wallet");
    for (const [text, says] of [
      ["1,5", "Write a number, like 25 or 0.5, with a point and no comma."],
      ["1.0000000001", "Write a number, like 25 or 0.5, with a point and no comma."],
      ["-3", "Write a number, like 25 or 0.5, with a point and no comma."],
      ["1e3", "Write a number, like 25 or 0.5, with a point and no comma."],
      ["0.999999999", "The least is 1 GRID."],
      ["1000.500000002", "The most is 1,000.500000001 GRID right now."],
      ["", "Write how many GRID you want to send."],
    ] as const) {
      write(text);
      await press("Send");
      expect(screen.getAllByRole("alert").some((a) => a.textContent === says), `${text}: ${says}`).toBe(true);
      expect(field()).toHaveFocus();
    }
    expect(post).not.toHaveBeenCalled();
    await press("All of it");
    expect(field()).toHaveValue("1000.500000001");
    await press("Send 1,000.500000001 GRID");
    expect(orders()[0]!.amount).toBe("1000500000001");
  });

  it("tells that it came back and why", async () => {
    now = can({ last: sent() });
    await show();
    expect(screen.getByText(/on the way to your wallet/)).toBeVisible();
    expect(document.body).toHaveFocus(); // he has pressed nothing yet
    now = can({ last: sent({ state: "came_back", reason: "you changed your wallet" }) });
    await later(40_000);
    expect(screen.getByText(/did not arrive/)).toHaveTextContent("25 GRID did not arrive and went back to your balance: you changed your wallet.");
    expect(moved).toHaveBeenCalledTimes(1);
  });

  it("keeps quiet about one that ended long before he came", async () => {
    now = can({ last: sent({ state: "arrived", signature: SIGNATURE, at: new Date(Date.now() - 16 * 60_000).toISOString() }) });
    await show();
    expect(screen.queryByText(/arrived/)).toBeNull();
    expect(button("Send GRID to my wallet")).toBeVisible();
  });

  it("is the same transfer after the page was loaded again, and tells of it when it has arrived", async () => {
    const before = await show();
    await lost();
    before.unmount();
    const next = await show();
    await lost();
    const [first, second] = orders();
    expect(second!.id).toBe(first!.id);
    next.unmount();

    // It had arrived there after all, and has ended while the page was loaded again.
    now = can({ most: grid(75), last: sent({ id: first!.id, state: "arrived", signature: SIGNATURE }) });
    await show();
    expect(screen.getByText(/arrived in your wallet that ends in hcpb\./)).toBeVisible();
    await press("Send GRID to my wallet");
    write("25");
    await press("Send 25 GRID");
    expect(orders()[2]!.id, "he has heard of that one, so this is another").not.toBe(first!.id);
  });

  it("knows what he sent in another tab, before he sends in this one", async () => {
    await show();
    now = can({ most: grid(75), last: sent({ state: "arrived", signature: SIGNATURE }) });
    act(() => void document.dispatchEvent(new Event("visibilitychange")));
    await later(0);
    expect(screen.getByText(/arrived in your wallet that ends in hcpb\./)).toBeVisible();
    now = can({ most: grid(50), last: sent({ id: "s-2" }) });
    await press("Send GRID to my wallet");
    expect(screen.getByText(/on the way to your wallet/)).toBeVisible();
    expect(screen.queryByRole("textbox"), "one at a time").toBeNull();
  });

  it("a press without an answer is that of one person, and not of the next one who signs in here", async () => {
    const hers = await show();
    await lost();
    hers.unmount();
    const his = render(page(mine({ id: "9" }), "ben"));
    await later(0);
    await press("Send GRID to my wallet");
    write("25");
    post.mockRejectedValueOnce(new TypeError("Failed to fetch"));
    await press("Send 25 GRID");
    his.unmount();
    await show();
    await press("Send GRID to my wallet");
    write("25");
    await press("Send 25 GRID");
    const [first, other, again] = orders();
    expect(other!.id).not.toBe(first!.id);
    expect(again!.id, "and hers is still the same transfer").toBe(first!.id);
  });

  it("works where the browser keeps nothing", async () => {
    const none = vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new DOMException("full", "QuotaExceededError");
    });
    await show();
    await lost();
    await press("Send 25 GRID");
    const [first, second] = orders();
    expect(second!.id).toBe(first!.id);
    none.mockRestore();
  });

  it("does not know how it ended while there is no answer", async () => {
    now = can({ last: sent() });
    await show();
    get.mockRejectedValue(new ApiError(503, "unavailable", ""));
    await later(40_000);
    expect(screen.getByText(/on the way to your wallet/)).toBeVisible();
    expect(screen.getByText("There is no answer right now. Nothing is lost, and this page keeps trying.")).toBeVisible();
    expect(moved).not.toHaveBeenCalled();
  });

  it("says why there is less to send, or nothing", async () => {
    now = can({ most: grid(40), waits: grid(60) });
    await show();
    await press("Send GRID to my wallet");
    expect(screen.getByText("Bought lately, to be sent a little later: 60 GRID.")).toBeVisible();
    await press("Cancel");
    expect(button("Send GRID to my wallet")).toHaveFocus();
  });

  it.each([
    [{ most: "0", waits: grid(100) }, "Bought lately, to be sent a little later: 100 GRID."],
    [{ most: grid(0.5), today: grid(0.5) }, "No more can be sent today. Tomorrow it goes on."],
    [{ most: grid(0.5) }, "There is nothing to send: the least is 1 GRID, and what is held for what runs now stays here."],
  ])("has no field when nothing can be sent: %o", async (less, says) => {
    now = can(less);
    await show();
    await press("Send GRID to my wallet");
    expect(screen.getByText(says)).toBeVisible();
    expect(screen.queryByRole("textbox")).toBeNull();
    expect(screen.getByRole("heading", { name: /^Send GRID to your wallet/ })).toHaveFocus();
    await press("Close");
  });

  it.each([
    ["insufficient_credit", 402, "There is less in your balance now. Nothing was sent."],
    ["tokens_too_new", 409, "Some of your tokens were bought lately and can be sent a little later. Nothing was sent."],
    ["daily_limit_reached", 403, "So much cannot be sent today any more. Nothing was sent."],
    ["wallet_changed", 409, "Your wallet has changed. Nothing was sent. Load this page again."],
    ["account_frozen", 403, "Nothing can be sent right now. Write to us, and we tell you why."],
    ["too_little", 400, "That is less than can be sent. Nothing was sent."],
    ["something new", 409, "That did not work. Please try again in a moment."],
  ])("says in plain words: %s", async (code, status, says) => {
    await show();
    await press("Send GRID to my wallet");
    write("25");
    post.mockRejectedValue(new ApiError(status, code, "words of the server"));
    const looks = get.mock.calls.length;
    await press("Send 25 GRID");
    expect(screen.getByText(says)).toBeVisible();
    expect(get.mock.calls.length).toBeGreaterThan(looks); // what he can send is another number now
  });

  it("says to an admin that only the owner sends", async () => {
    now = { offered: false, owner_only: true } as Sending;
    await show();
    expect(screen.getByText("Only the owner of this workspace can send its GRID to a wallet.")).toBeVisible();
    expect(screen.queryByRole("button", { name: "Send GRID to my wallet" })).toBeNull();
  });

  it("is not there for a member, without a wallet, or while the wallet is new", async () => {
    now = { offered: false } as Sending;
    const { rerender } = await show();
    expect(screen.queryByTestId("send")).toBeNull();
    now = can();
    rerender(page(mine({ id: "8", usable: false })));
    await later(0);
    expect(screen.queryByTestId("send")).toBeNull();
    get.mockClear();
    rerender(page({ network: "devnet", connects_ping: true, wallet: null }));
    await later(60_000);
    expect(screen.queryByTestId("send")).toBeNull();
    expect(get).not.toHaveBeenCalled();
  });

  it("asks no more where nothing can be sent at all", async () => {
    get.mockRejectedValue(new ApiError(404, "not_found", ""));
    await show();
    await later(120_000);
    expect(get).toHaveBeenCalledTimes(1);
  });
});

it("stands in the list with its transfer, and what came back with its reason", () => {
  const at = "2026-12-26T07:00:00Z";
  render(
    <History
      workspace={WORKSPACE}
      topups={[]}
      network="devnet"
      changed={() => {}}
      lines={[
        { id: 6, at, kind: "send_back", amount: grid(7) },
        { id: 5, at, kind: "send", amount: `-${grid(7)}`, state: "came_back" },
        { id: 4, at, kind: "send", amount: `-${grid(10)}`, ends_in: "hcpb", state: "on_its_way" },
        { id: 3, at, kind: "send_back", amount: grid(5), ends_in: "hcpb", reason: "you changed your wallet" },
        { id: 2, at, kind: "send", amount: `-${grid(5)}`, ends_in: "hcpb", state: "came_back" },
        { id: 1, at, kind: "send", amount: `-${grid(25)}`, ends_in: "hcpb", state: "arrived", signature: SIGNATURE },
      ]}
    />,
  );
  const [theirs, another, way, back, failed, arrived] = screen.getAllByTestId("line");
  // A member who is neither owner nor admin does not hear whose wallet it was.
  expect(theirs).toHaveTextContent(/Came back, not sent to a member's wallet.*\+7 GRID/);
  expect(another).toHaveTextContent(/Sent to a member's wallet.*−7 GRID/);
  expect(way).toHaveTextContent(/Sent to the wallet that ends in hcpb.*On its way.*−10 GRID/);
  expect(back).toHaveTextContent(/Came back, not sent to the wallet that ends in hcpb.*You changed your wallet.*\+5 GRID/);
  expect(within(failed!).queryByRole("link")).toBeNull();
  expect(within(arrived!).getByRole("link", { name: /^See the transfer/ })).toHaveAttribute("href", expect.stringContaining(SIGNATURE));
});
