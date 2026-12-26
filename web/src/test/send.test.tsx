/**
 * Sending GRID from the balance to one's own wallet, on /balance/send. It is money, so the page asks him to
 * look once more, sends nothing twice, says nothing that it does not know, and names the wallet that it showed.
 */
import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import * as React from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ApiError } from "@/lib/api";
import type { BalanceLine, OwnerWallet, Send, Sending } from "@/lib/types";
import { MOMENT } from "@/lib/use-settled";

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

vi.mock("@/lib/use-workspace", () => ({ useWorkspaceLink: () => (href: string) => href }));

import { history } from "@/components/balance/lines";
import { SendToWallet } from "@/components/balance/send";
import { Ledger } from "@/design";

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
const LOOK = "Look at it once more";
/** He presses when the button takes a press: one that has only just come waits a moment. */
const press = async (name: string | RegExp) => {
  if (button(name).hasAttribute("disabled")) await later(MOMENT);
  fireEvent.click(button(name));
  await later(0);
};
const field = () => screen.getByRole("textbox");
const write = (value: string) => fireEvent.change(field(), { target: { value } });
/** The page's heading says where he is: how many, is this right, and what became of it. */
function Page({ wallet, person, has = 100 }: { wallet: OwnerWallet; person: string; has?: number }) {
  const [title, setTitle] = React.useState("");
  return (
    <>
      <h1>{title || "Send to my wallet"}</h1>
      <SendToWallet
        workspace={WORKSPACE}
        person={person}
        wallet={wallet.wallet!}
        network={wallet.network}
        all={BigInt(grid(has))}
        available={grid(has)}
        moved={moved}
        setTitle={setTitle}
      />
    </>
  );
}
const page = (wallet = mine(), person = "ada") => <Page wallet={wallet} person={person} />;
const heading = () => screen.getByRole("heading", { level: 1 }).textContent;
/** He writes how many, and looks at it once more. */
const fill = async (value: string) => {
  write(value);
  await press(LOOK);
};
const show = async (wallet = mine()) => {
  const shown = render(page(wallet));
  await later(0);
  return shown;
};
/** He looks at it once more and presses, and no answer comes. */
const lost = async () => {
  await fill("25");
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
    expect(screen.getByLabelText("How many GRID?")).toBe(field());
    expect(screen.getByText("You can send up to 100 GRID.")).toBeVisible();
    await fill("25");
    // Not sent yet: he sees how many, to which wallet, and that nobody can bring them back.
    expect(post).not.toHaveBeenCalled();
    expect(heading()).toBe("Is this right?");
    expect(screen.queryByRole("textbox")).toBeNull();
    expect(screen.getByTestId("send")).toHaveTextContent(/You send25 GRID.*My Ping wallet, ends in hcpb.*Not even we can bring it back\./);
    expect(screen.getByTestId("stays")).toHaveTextContent("75");
    await later(MOMENT);
    fireEvent.click(button("Send 25 GRID"));
    fireEvent.click(button("One moment."));
    await later(0);
    expect(post.mock.calls).toEqual([
      [PATH, { id: expect.stringMatching(/^[0-9a-f-]{36}$/), workspace_id: WORKSPACE, amount: grid(25), wallet: "7" }],
    ]);

    expect(heading()).toBe("Sent.");
    const news = screen.getByText(/on their way to My Ping wallet, which ends in hcpb/);
    expect(news.closest("[role=status]")).not.toBeNull();
    expect(screen.getByTestId("stays")).toHaveTextContent("75");
    expect(screen.queryByRole("button")).toBeNull(); // one at a time
    expect(screen.getByRole("link", { name: "Good" })).toHaveAttribute("href", "/balance");
    expect(moved).toHaveBeenCalledTimes(1);

    now = can({ most: grid(75), last: sent({ state: "arrived", signature: SIGNATURE }) });
    await later(40_000);
    expect(heading()).toBe("It has arrived.");
    expect(screen.getByText(/arrived in your wallet that ends in hcpb\./)).toHaveTextContent("25 GRID arrived in your wallet that ends in hcpb.");
    expect(screen.getByText(/^Your wallet app may not list test GRID yet/)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: /^See the transfer/ })).toHaveAttribute(
      "href",
      `https://explorer.solana.com/tx/${SIGNATURE}?cluster=devnet`,
    );
    expect(moved).toHaveBeenCalledTimes(2);
    const looks = get.mock.calls.length;
    await later(120_000);
    expect(get).toHaveBeenCalledTimes(looks); // nothing is on its way, nobody asks
    await press("Send more");
    expect(heading()).toBe("Send to my wallet");
    expect(field()).toHaveValue("");
  });

  it("goes back to the amount he wrote when it is not right", async () => {
    await show();
    await fill("25");
    await press("Change it");
    expect(heading()).toBe("Send to my wallet");
    expect(field()).toHaveValue("25");
    expect(post).not.toHaveBeenCalled();
  });

  it("does not leave him at “Is this right?” when it no longer is", async () => {
    await show();
    await fill("25");
    now = can({ most: grid(20) }); // sent from another tab, or used by a phone
    act(() => void document.dispatchEvent(new Event("visibilitychange")));
    await later(1_000);
    expect(field()).toHaveValue("25");
    expect(screen.getByText("The most is 20 GRID right now.")).toBeVisible();
  });

  it("is the same transfer when the answer was lost, and another one with another amount", async () => {
    await show();
    await fill("25");
    post.mockRejectedValueOnce(new TypeError("Failed to fetch"));
    await press("Send 25 GRID");
    expect(screen.getByText("There is no answer right now. Press the button once more: it is sent only once.")).toBeVisible();
    post.mockRejectedValueOnce(new ApiError(502, "bff_unreachable", ""));
    await press("Send 25 GRID");
    await press("Change it");
    await fill("30");
    post.mockRejectedValueOnce(new ApiError(409, "send_open", ""));
    await press("Send 30 GRID");
    expect(screen.getByText(/^Something is on its way to your wallet already\./)).toBeVisible();
    await press(LOOK);
    await press("Send 30 GRID");
    const [first, again, other, next] = orders();
    expect(again!.id).toBe(first!.id);
    expect(other!.id).not.toBe(first!.id);
    expect(next!.id).not.toBe(other!.id); // a refusal is a definite answer
  });

  it("sends nothing when the first button is pressed twice, and none of the presses that come at once", async () => {
    await show();
    write("25");
    const first = button(LOOK);
    fireEvent.click(first);
    fireEvent.click(first);
    await later(0);
    expect(heading()).toBe("Is this right?");
    const last = button("Send 25 GRID");
    expect(last).not.toBe(first);
    expect(last).toBeDisabled();
    expect(button("Change it")).toBeDisabled();
    fireEvent.click(last);
    fireEvent.submit(last.closest("form")!); // Enter
    await later(MOMENT - 100);
    fireEvent.click(last);
    fireEvent.submit(last.closest("form")!);
    expect(post).not.toHaveBeenCalled();
    expect(heading()).toBe("Is this right?");

    await later(200);
    expect(last).toBeEnabled();
    fireEvent.click(last);
    fireEvent.click(last);
    await later(0);
    expect(orders()).toHaveLength(1);
  });

  it.each([
    [429, "rate_limited", "That did not work. Try again in a moment."],
    [401, "unauthenticated", "That did not work. Try again in a moment."],
    [404, "not_offered", "That did not work. Try again in a moment."],
    [403, "owner_only", "Only the owner can send GRID from here to a wallet."],
  ])("stays the same transfer when something on the way refuses the next press: %i %s", async (status, code, says) => {
    await show();
    await lost();
    post.mockRejectedValueOnce(new ApiError(status, code, ""));
    await press("Send 25 GRID");
    expect(screen.getByText(says)).toBeVisible();
    expect(screen.queryByText(/nothing was sent/i)).toBeNull(); // nobody knows that
    await press(LOOK);
    await press("Send 25 GRID");
    const [first, second, third] = orders();
    expect([second!.id, third!.id]).toEqual([first!.id, first!.id]);
    expect(screen.getByText(/on their way to/)).toBeVisible();
  });

  it("stays the same transfer when he changes it, or tries another amount in between", async () => {
    await show();
    await lost();
    await press("Change it");
    const looks = get.mock.calls.length;
    await later(20_000);
    expect(get.mock.calls.length).toBeGreaterThan(looks + 2); // it may still arrive there
    await later(300_000);
    const all = get.mock.calls.length;
    await later(300_000);
    expect(get).toHaveBeenCalledTimes(all); // it did not, and he can press again

    await lost();
    await press("Change it");
    await fill("30");
    post.mockRejectedValueOnce(new ApiError(409, "tokens_too_new", ""));
    await press("Send 30 GRID");
    await fill("25");
    await press("Send 25 GRID");
    const [first, second, other, third] = orders();
    expect([second!.id, third!.id]).toEqual([first!.id, first!.id]);
    expect(other!.id).not.toBe(first!.id);
  });

  it.each([
    ["on_its_way", /on their way to My Ping wallet, which ends in hcpb\. That takes a minute or two\./],
    ["arrived", /arrived in your wallet that ends in hcpb\./],
    ["came_back", /did not arrive and went back to your balance\./],
  ] as const)("finds by itself what arrived without an answer: %s", async (state, says) => {
    await show();
    post.mockImplementationOnce(async (_, { id }) => {
      now = can({ most: grid(75), last: sent({ id, state }) });
      throw new TypeError("Failed to fetch");
    });
    await fill("25");
    await press("Send 25 GRID");
    expect(screen.getByText(says).closest("[role=status]")).not.toBeNull();
    expect(screen.queryByRole("textbox")).toBeNull(); // no second press without a thought
    expect(screen.queryByText(/Press the button once more/)).toBeNull();
    expect(moved).toHaveBeenCalled();
    if (state === "on_its_way") return;
    // He has heard of that one, so this is another.
    await press("Send more");
    await fill("25");
    await press("Send 25 GRID");
    const [first, next] = orders();
    expect(next!.id).not.toBe(first!.id);
  });

  it("does not speak of a minute or two when it has taken longer", async () => {
    now = can({ last: sent({ at: new Date(Date.now() - 6 * 60_000).toISOString() }) });
    await show();
    expect(screen.getByText(/on their way to/)).toHaveTextContent(
      "25 GRID are on their way to My Ping wallet, which ends in hcpb. It takes longer than usual. Nothing is lost: they arrive, or they go back to your balance.",
    );
  });

  it("sends all of it to the last digit, and takes no comma for a point", async () => {
    now = can({ most: "1000500000001" });
    await show();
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
      await press(LOOK);
      expect(field(), `${text}: ${says}`).toHaveAccessibleDescription(says);
      expect(field()).toHaveFocus();
    }
    expect(post).not.toHaveBeenCalled();
    await press("The most, 1,000.5 GRID"); // he has less by now
    expect(field()).toHaveValue("1000.500000001");
    await press(LOOK);
    await press("Send 1,000.500000001 GRID");
    expect(orders()[0]!.amount).toBe("1000500000001");
  });

  it("tells that it came back and why", async () => {
    now = can({ last: sent() });
    await show();
    expect(screen.getByText(/on their way to/)).toBeVisible();
    expect(document.body).toHaveFocus(); // he has pressed nothing yet
    now = can({ last: sent({ state: "came_back", reason: "you changed your wallet" }) });
    await later(40_000);
    expect(screen.getByText(/did not arrive/)).toHaveTextContent("25 GRID did not arrive and went back to your balance: you changed your wallet.");
    expect(heading()).toBe("It came back.");
    expect(moved).toHaveBeenCalledTimes(1);
  });

  it("keeps quiet about one that ended long before he came", async () => {
    now = can({ last: sent({ state: "arrived", signature: SIGNATURE, at: new Date(Date.now() - 16 * 60_000).toISOString() }) });
    await show();
    expect(screen.queryByText(/arrived/)).toBeNull();
    expect(field()).toBeVisible();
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
    await press("Send more");
    await fill("25");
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
    act(() => void document.dispatchEvent(new Event("visibilitychange")));
    await later(0);
    expect(screen.getByText(/on their way to/)).toBeVisible();
    expect(screen.queryByRole("textbox"), "one at a time").toBeNull();
  });

  it("a press without an answer is that of one person, and not of the next one who signs in here", async () => {
    const hers = await show();
    await lost();
    hers.unmount();
    const his = render(page(mine({ id: "9" }), "ben"));
    await later(0);
    await fill("25");
    post.mockRejectedValueOnce(new TypeError("Failed to fetch"));
    await press("Send 25 GRID");
    his.unmount();
    await show();
    await fill("25");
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
    expect(screen.getByText(/on their way to/)).toBeVisible();
    expect(screen.getByText("There is no answer right now. Nothing is lost, and this page keeps trying.")).toBeVisible();
    expect(moved).not.toHaveBeenCalled();
  });

  it("says what the limit of today is, and says it once", async () => {
    now = can({ most: grid(1000), today: grid(1000) });
    render(<Page wallet={mine()} person="ada" has={2310.4} />);
    await later(0);
    const send = screen.getByTestId("send");
    expect(send).toHaveTextContent("You can send up to 1,000 GRID today.");
    // That is not all he has, so it is not called so.
    expect(screen.queryByRole("button", { name: /^All/ })).toBeNull();
    for (const [text, says] of [["0", "The least is 1 GRID."], ["999999", "The most is 1,000 GRID today."]] as const) {
      write(text);
      await press(LOOK);
      expect(field()).toHaveAccessibleDescription(says);
      expect(send).not.toHaveTextContent(/You can send up to|More than that/);
    }
    await press("The most, 1,000 GRID");
    expect(field()).toHaveValue("1000");
    expect(send).not.toHaveTextContent(/The most is/);
  });

  it("says at each press what is wrong, also when it stood there before", async () => {
    await show();
    write("999999");
    await later(1_000); // he has stopped typing
    const alert = () => screen.getByText("The most is 100 GRID right now.");
    let before = alert();
    expect(before).not.toHaveAttribute("data-asked");
    for (const _ of [1, 2]) {
      act(() => button(LOOK).focus());
      await press(LOOK);
      // A new alert with the same words is read out once more. The number is marked, so the next one takes its place.
      expect(alert()).not.toBe(before);
      expect(alert()).toHaveAttribute("role", "alert");
      expect(alert()).toHaveAttribute("data-asked");
      expect(field()).toHaveFocus();
      const { selectionStart, selectionEnd } = field() as HTMLInputElement;
      expect([selectionStart, selectionEnd]).toEqual([0, 6]);
      before = alert();
    }
    expect(heading()).toBe("Send to my wallet");
  });

  it("says why there is less to send, or nothing", async () => {
    now = can({ most: grid(40), waits: grid(60) });
    await show();
    expect(screen.getByText("Bought lately, to be sent a little later: 60 GRID.")).toBeVisible();
    expect(screen.getByText("You can send up to 40 GRID.")).toBeVisible();
  });

  it.each([
    [{ most: "0", waits: grid(100) }, "Bought lately, to be sent a little later: 100 GRID."],
    [{ most: grid(0.5), today: grid(0.5) }, "No more can be sent today. Tomorrow it goes on."],
    [{ most: grid(0.5) }, "There is nothing to send: the least is 1 GRID, and what is set aside for what is open now stays here."],
  ])("has no field when nothing can be sent: %o", async (less, says) => {
    now = can(less);
    await show();
    expect(screen.getByText(says)).toBeVisible();
    expect(screen.queryByRole("textbox")).toBeNull();
    expect(screen.queryByRole("button")).toBeNull();
  });

  it.each([
    ["insufficient_credit", 402, "There is less in your balance now. Nothing was sent."],
    ["tokens_too_new", 409, "Some of your GRID were bought lately and can be sent a little later. Nothing was sent."],
    ["daily_limit_reached", 403, "So much cannot be sent today any more. Nothing was sent."],
    ["wallet_changed", 409, "Your wallet has changed. Nothing was sent. Load this page again."],
    ["account_frozen", 403, "Nothing can be sent right now. Write to us, and we tell you why."],
    ["too_little", 400, "That is less than can be sent. Nothing was sent."],
    ["something new", 409, "That did not work. Try again in a moment."],
  ])("says in plain words: %s", async (code, status, says) => {
    await show();
    await fill("25");
    post.mockRejectedValue(new ApiError(status, code, "words of the server"));
    const looks = get.mock.calls.length;
    await press("Send 25 GRID");
    expect(screen.getByText(says)).toBeVisible();
    expect(get.mock.calls.length).toBeGreaterThan(looks); // what he can send is another number now
  });

  it("says to an admin that only the owner sends", async () => {
    now = { offered: false, owner_only: true } as Sending;
    await show();
    expect(screen.getByText("Only the owner can send GRID from here to a wallet.")).toBeVisible();
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("has no field where nothing can be sent, and says since when a new wallet can be used", async () => {
    now = { offered: false } as Sending;
    const { rerender } = await show();
    expect(screen.getByText(/^Nothing can be sent from here right now\./)).toBeVisible();
    expect(screen.queryByRole("textbox")).toBeNull();
    now = can();
    rerender(page(mine({ id: "8", usable: false })));
    await later(0);
    expect(screen.getByTestId("send-waits")).toHaveTextContent(/ends in hcpb is new\. For your safety nothing is sent to it before .+ Until then your GRID stay here\./);
    expect(screen.queryByRole("textbox")).toBeNull();
  });

  it("asks no more where nothing can be sent at all", async () => {
    for (const [status, code, says] of [
      [404, "not_found", /^Nothing can be sent from here right now\./],
      [403, "owner_only", /^Only the owner can send GRID from here to a wallet\./],
    ] as const) {
      get.mockClear();
      get.mockRejectedValue(new ApiError(status, code, ""));
      await show();
      await later(120_000);
      expect(get).toHaveBeenCalledTimes(1);
      expect(screen.getByText(says)).toBeVisible();
      cleanup();
    }
  });
});

it("stands in the history with its transfer, and what came back with its reason", () => {
  const at = "2026-12-26T07:00:00Z";
  const lines: BalanceLine[] = [
    { id: 6, at, kind: "send_back", amount: grid(7) },
    { id: 5, at, kind: "send", amount: `-${grid(7)}`, state: "came_back" },
    { id: 4, at, kind: "send", amount: `-${grid(10)}`, ends_in: "hcpb", state: "on_its_way" },
    { id: 3, at, kind: "send_back", amount: grid(5), ends_in: "hcpb", reason: "you changed your wallet" },
    { id: 2, at, kind: "send", amount: `-${grid(5)}`, ends_in: "hcpb", state: "came_back" },
    { id: 1, at, kind: "send", amount: `-${grid(25)}`, ends_in: "hcpb", state: "arrived", signature: SIGNATURE },
  ];
  render(<Ledger lines={history({ lines, has: BigInt(grid(1000)), topups: [], names: { receipt: String }, network: "devnet" })} />);
  const [theirs, another, way, back, failed, arrived] = screen.getAllByRole("listitem");
  // A member who is neither owner nor admin does not hear whose wallet it was.
  expect(theirs).toHaveTextContent(/The wallet of a member\..*\+7/);
  expect(another).toHaveTextContent(/The wallet of a member\..*−7/);
  expect(way).toHaveTextContent(/hcpb.*On its way.*−10/);
  expect(back).toHaveTextContent(/It did not arrive\. You changed your wallet\..*\+5/);
  expect(within(failed!).queryByRole("link", { name: /transfer/ })).toBeNull();
  expect(within(arrived!).getByRole("link", { name: /see the transfer/ })).toHaveAttribute("href", expect.stringContaining(SIGNATURE));
});
