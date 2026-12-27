import * as React from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { ApiError } from "@/lib/api";
import { formatWhen } from "@/lib/format";
import type { OwnerWallet, PingAsk } from "@/lib/types";
import { MOMENT } from "@/lib/use-settled";
import { useFresh } from "@/lib/use-while-seen";

const PATH = "/api/v1/provide/earnings/wallet";
const HIS = "7cVfgArCheMR6Cs4t6vz5rfnqd56vZq4ndaBrY5xhcpb";
const OTHER = "9WzDXwBbmkg8ZTbNMqUxvQRAyrZzDsGYdLVL9zYtAWWM";
const LINK = "cash://connect?to=iogrid&ask=0123456789abcdefghijABCDEFGHIJ01";
const KEY = "iogrid.connects-ping";

const { get, post, put, del, signOut } = vi.hoisted(() => ({
  get: vi.fn(),
  post: vi.fn(),
  put: vi.fn(async () => ({})),
  del: vi.fn(),
  signOut: vi.fn(),
}));
vi.mock("next-auth/react", () => ({ signOut }));
vi.mock("@/lib/api", async (original) => ({
  ...(await original<typeof import("@/lib/api")>()),
  browserApi: () => ({ get, post, put, del }),
}));

import { PingWallet } from "@/components/wallet/ping-wallet";

const none: OwnerWallet = { network: "devnet", wallet: null, connects_ping: true };
const has = (address = HIS, more: object = {}): OwnerWallet => ({
  network: "devnet",
  connects_ping: true,
  wallet: { id: "7", address, set_at: "2026-12-26T06:00:00Z", usable_at: "2026-12-26T06:10:00Z", usable: true, ping: true, ...more },
});
const waiting: PingAsk = { id: "a-1", state: "waiting", link: LINK, good_until: new Date(Date.now() + 600_000).toISOString() };
const proven: PingAsk = { id: "a-1", state: "proven", starts_with: "7cVf", ends_in: "hcpb", good_until: waiting.good_until };

/** What the ledger says now. */
let mine: OwnerWallet;
let asked: PingAsk | (() => never);
const later = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));
const button = (name: string | RegExp) => screen.getByRole("button", { name });
/** He presses when the button takes a press: one that has only just come waits a moment. */
const press = async (name: string | RegExp) => {
  if (button(name).hasAttribute("disabled")) await later(MOMENT);
  fireEvent.click(button(name));
  await later(0);
};
/** As "Send to my wallet" has it. The page itself is in send.test.tsx. */
function Card() {
  const { value, set } = useFresh<OwnerWallet>(PATH);
  return value ? <PingWallet mine={value} onChange={set} here="/balance/send" /> : null;
}
const show = async () => {
  const page = render(<Card />);
  await later(0);
  return page;
};
const agent = (userAgent: string) => vi.spyOn(navigator, "userAgent", "get").mockReturnValue(userAgent);

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  for (const mock of [get, post, del, signOut]) mock.mockReset();
  sessionStorage.clear();
  mine = none;
  asked = waiting;
  get.mockImplementation(async (path: string) => {
    if (path === PATH) return mine;
    if (path.startsWith("/api/v1/customer/billing/sends")) return { offered: false };
    return typeof asked === "function" ? asked() : asked;
  });
  post.mockImplementation(async (path: string) => {
    if (path === `${PATH}/connect`) return waiting;
    mine = path === `${PATH}/disconnect` ? none : has();
    return mine;
  });
  del.mockResolvedValue(none);
});
afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe("a Ping wallet", () => {
  it("is not spoken of without the setting", async () => {
    mine = { network: "devnet", wallet: null };
    await show();
    expect(screen.queryByRole("button")).toBeNull();
    expect(screen.queryByText(/Ping/)).toBeNull();
  });

  it("is a choice, then a code to scan, then a question, and only the yes connects", async () => {
    await show();
    await press("Connect my Ping wallet");
    expect(post.mock.calls).toEqual([[`${PATH}/connect`, {}]]);
    expect(screen.getByRole("img", { name: "QR code that opens Ping" })).toBeVisible();
    expect(screen.getByRole("link", { name: "Ping is on this device" })).toHaveAttribute("href", LINK);
    expect(screen.getByRole("heading", { name: "Connect your Ping wallet" })).toHaveFocus();
    expect(screen.queryByRole("button", { name: "Yes" })).toBeNull();

    asked = proven;
    await later(2_100);
    const question = screen.getByRole("heading", { name: "Connect the wallet that starts with 7cVf and ends in hcpb?" });
    expect(question).toHaveFocus();
    expect(screen.getByText(/^Ping shows you the same eight characters\. .* nothing can be taken from it\.$/)).toBeVisible();
    await later(10_000);
    expect(post).toHaveBeenCalledTimes(1); // nothing by itself

    await press("Yes");
    expect(post).toHaveBeenLastCalledWith(`${PATH}/connect/a-1`, {});
    expect(screen.getByText("The wallet that ends in hcpb is connected.")).toHaveFocus();
    expect(sessionStorage.getItem(KEY)).toBeNull();

    // Where "Yes" stood stands "Disconnect" now: a second press on "Yes" does not take the wallet off again.
    fireEvent.click(button(/^Disconnect/));
    await later(0);
    expect(post).toHaveBeenCalledTimes(2);
    await press(/^Disconnect/);
    expect(screen.getByRole("heading", { name: "Disconnect the wallet that ends in hcpb?" })).toBeVisible();
    fireEvent.click(button("Disconnect")); // the second of rest: a double press answers nothing
    await later(0);
    expect(post).toHaveBeenCalledTimes(2);
    await later(1_100);
    await press("Disconnect");
    expect(post).toHaveBeenLastCalledWith(`${PATH}/disconnect`, { id: "7" });
    // What he earns goes into his balance again, and a wallet that he connects later changes that not by itself.
    expect(put).toHaveBeenLastCalledWith("/api/v1/provide/earnings/choice", { goes_to: "balance" });
    expect(screen.getByText("Your wallet is disconnected. Nothing more is sent to it.")).toHaveFocus();
    expect(button("Connect my Ping wallet")).toBeVisible();
  });

  it("says so when it is disconnected, and what he earns did not go back into his balance", async () => {
    mine = has();
    put.mockRejectedValueOnce(new Error("no answer"));
    await show();
    await press(/^Disconnect/);
    await later(1_100);
    await press("Disconnect");
    expect(
      screen.getByText(
        "Your wallet is disconnected. Nothing more is sent to it. If what your computers earn went to it by itself, that now waits for your next wallet.",
      ),
    ).toHaveFocus();
    expect(button("Connect my Ping wallet")).toBeVisible();
  });

  it("is a button that opens Ping on a phone", async () => {
    agent("Mozilla/5.0 (iPhone; CPU iPhone OS 26_1 like Mac OS X)");
    await show();
    await press("Connect my Ping wallet");
    expect(screen.getByRole("link", { name: "Open Ping" })).toHaveAttribute("href", LINK);
    expect(screen.queryByRole("img")).toBeNull();
  });

  it("goes on at once when he comes back from Ping, also after a reload", async () => {
    sessionStorage.setItem(KEY, "a-1");
    await show();
    expect(get).toHaveBeenCalledWith(`${PATH}/connect/a-1`);
    const looks = vi.spyOn(document, "hidden", "get").mockReturnValue(true);
    asked = proven;
    await later(10_000);
    expect(screen.queryByText(/hcpb/)).toBeNull(); // nobody asks while he is away
    looks.mockReturnValue(false);
    fireEvent(document, new Event("visibilitychange"));
    await later(0);
    expect(screen.getByRole("heading", { name: "Connect the wallet that starts with 7cVf and ends in hcpb?" })).toBeVisible();
  });

  it("forgets an old try of this tab without a word", async () => {
    sessionStorage.setItem(KEY, "a-0");
    asked = { id: "a-0", state: "too_old" };
    await show();
    expect(button("Connect my Ping wallet")).toBeVisible();
    expect(sessionStorage.getItem(KEY)).toBeNull();
  });

  it("connects nothing after a No, and nothing after Cancel", async () => {
    asked = proven;
    await show();
    await press("Connect my Ping wallet");
    await press("Cancel");
    expect(del).toHaveBeenCalledWith(`${PATH}/connect/a-1`);
    expect(screen.getByText("Nothing was connected.")).toHaveFocus();

    del.mockRejectedValue(new ApiError(502, "bff_unreachable", ""));
    await press("Connect my Ping wallet");
    await later(2_100);
    // It is another one's: the ask is thrown away, here and at the server.
    await press("No, this is not my wallet");
    expect(del).toHaveBeenCalledTimes(2);
    expect(del).toHaveBeenLastCalledWith(`${PATH}/connect/a-1`);
    expect(sessionStorage.getItem(KEY)).toBeNull();
    await later(10_000);
    expect(screen.queryByText(/hcpb/)).toBeNull();
    expect(button("Connect my Ping wallet")).toBeVisible();
    expect(post.mock.calls.every(([path]) => path === `${PATH}/connect`)).toBe(true);
  });

  it("offers a new code when this one is too old, before and at the yes", async () => {
    await show();
    await press("Connect my Ping wallet");
    asked = { id: "a-1", state: "too_old" };
    await later(2_100);
    expect(screen.getByRole("heading", { name: "This code is no longer good." })).toHaveFocus();
    asked = proven;
    await press("Get a new one");
    await later(2_100);
    post.mockRejectedValue(new ApiError(410, "ask_expired", ""));
    await press("Yes");
    expect(button("Get a new one")).toBeVisible();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("asks again when the answer to his yes was lost, and does not say it is connected", async () => {
    await show();
    await press("Connect my Ping wallet");
    asked = proven;
    await later(2_100);
    post.mockRejectedValueOnce(new TypeError("Failed to fetch"));
    await press("Yes");
    expect(screen.getByRole("alert")).toHaveTextContent("No connection. Try again.");
    await press("Yes");
    expect(screen.getByText("The wallet that ends in hcpb is connected.")).toBeVisible();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("shows the wallet when his yes had arrived, and he says no because he heard nothing", async () => {
    await show();
    await press("Connect my Ping wallet");
    asked = proven;
    await later(2_100);
    post.mockRejectedValueOnce(new TypeError("Failed to fetch"));
    await press("Yes");
    // Without an answer to the no either, nobody knows it, and the question stays.
    del.mockRejectedValueOnce(new TypeError("Failed to fetch"));
    await press("No, this is not my wallet");
    expect(screen.getByRole("alert")).toHaveTextContent("No connection. Try again.");
    expect(screen.queryByText("Nothing was connected.")).toBeNull();
    del.mockResolvedValueOnce(has()); // the ledger leaves a wallet that is connected
    await press("No, this is not my wallet");
    expect(screen.getByText("The wallet that ends in hcpb is connected.")).toHaveFocus();
    expect(screen.queryByText("Nothing was connected.")).toBeNull();
    expect(button(/^Disconnect/)).toBeVisible();
  });

  it("knows when he has said yes in another tab", async () => {
    await show();
    await press("Connect my Ping wallet");
    asked = { ...proven, state: "connected" };
    mine = has();
    await later(2_100);
    expect(screen.getByText("The wallet that ends in hcpb is connected.")).toBeVisible();
    expect(button(/^Disconnect/)).toBeVisible();
  });

  it("says that the wallet is another account's, and which one it would replace", async () => {
    mine = has(OTHER, { ping: false });
    await show();
    expect(button(/^Disconnect.*the wallet that ends in AWWM$/)).toBeVisible(); // any wallet
    await press("Connect my Ping wallet");
    asked = proven;
    await later(2_100);
    expect(screen.getByText(/It takes the place of the one that starts with 9WzD and ends in AWWM\.$/)).toBeVisible();
    post.mockRejectedValue(new ApiError(409, "wallet_taken", ""));
    await press("Yes");
    expect(screen.getByRole("alert")).toHaveTextContent("This wallet belongs to another ioGrid account. Nothing was changed.");
    expect(button("Connect my Ping wallet")).toBeVisible();
  });

  it("says that a wallet with the same last four alone is another one", async () => {
    mine = has();
    sessionStorage.setItem(KEY, "a-1");
    asked = { ...proven, starts_with: "9WzD" };
    await show();
    expect(screen.getByRole("heading", { name: "Connect the wallet that starts with 9WzD and ends in hcpb?" })).toBeVisible();
    expect(screen.getByText(/It takes the place of the one that starts with 7cVf and ends in hcpb\.$/)).toBeVisible();
  });

  it("asks for a new sign-in and leads back here", async () => {
    post.mockRejectedValue(new ApiError(403, "sign_in_again", "Sign in again first."));
    await show();
    await press("Connect my Ping wallet");
    expect(screen.getByRole("alert")).toHaveTextContent("Sign in again first.");
    await press("Sign in again");
    expect(signOut).toHaveBeenCalledWith({ callbackUrl: "/in?to=%2Fbalance%2Fsend" });
  });

  it("says when there is no answer, and goes on", async () => {
    await show();
    await press("Connect my Ping wallet");
    asked = () => {
      throw new ApiError(503, "billing_unavailable", "");
    };
    await later(2_100);
    expect(screen.getByText("There is no answer right now. This page keeps trying.")).toBeVisible();
    asked = proven;
    await later(2_100);
    expect(button("Yes")).toBeVisible();
  });

  it("takes no yes that was a press on something else", async () => {
    await show();
    await press("Connect my Ping wallet");
    asked = proven;
    // The question comes by itself, under a finger that is on its way to what stood there.
    for (let i = 0; i < 40 && !screen.queryByRole("button", { name: "Yes" }); i++) await later(100);
    fireEvent.click(button("Yes"));
    await later(0);
    expect(post).toHaveBeenCalledTimes(1);
    await press("Yes");
    expect(post).toHaveBeenCalledTimes(2);
  });

  it("does not take him away from a field that he fills in", async () => {
    render(<input aria-label="Tokens" />);
    await show();
    await press("Connect my Ping wallet");
    screen.getByLabelText("Tokens").focus();
    asked = proven;
    await later(2_100);
    expect(button("Yes")).toBeVisible();
    expect(screen.getByLabelText("Tokens")).toHaveFocus();
  });

  it("copies the link for a Ping that runs on a phone here, and says so when it cannot", async () => {
    const write = vi.fn().mockResolvedValueOnce(undefined).mockRejectedValueOnce(new DOMException("no", "NotAllowedError"));
    Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText: write } });
    try {
      await show();
      await press("Connect my Ping wallet");
      await press("Copy the link");
      expect(write).toHaveBeenCalledWith(LINK);
      expect(screen.getByText("The link is copied.")).toBeVisible();
      await press("Copy the link");
      expect(screen.getByText(/^Your browser did not copy it\./)).toBeVisible();
    } finally {
      Reflect.deleteProperty(navigator, "clipboard");
    }
  });

  it("lets go of a wallet without the setting, also of one that is still new", async () => {
    mine = { ...has(HIS, { usable: false, usable_at: new Date(Date.now() + 600_000).toISOString() }), connects_ping: undefined };
    await show();
    expect(screen.queryByRole("button", { name: /^Connect/ })).toBeNull();
    await press(/^Disconnect/);
    await later(1_100);
    await press("Keep it");
    expect(screen.queryByRole("heading", { name: /^Disconnect/ })).toBeNull();
    expect(post).not.toHaveBeenCalled();
    await press(/^Disconnect/);
    await later(1_100);
    await press("Disconnect");
    expect(post).toHaveBeenCalledWith(`${PATH}/disconnect`, { id: "7" });
  });
});
