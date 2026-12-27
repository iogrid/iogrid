/**
 * The page /balance/send as a whole: who has no wallet connects one there, reads that it is connected, and goes on
 * in the same place. The steps of sending themselves are in send.test.tsx.
 */
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import type { OwnerWallet, PingAsk } from "@/lib/types";
import { MOMENT } from "@/lib/use-settled";

const { get, post, put } = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn(), put: vi.fn(async () => ({})) }));
vi.mock("next-auth/react", () => ({ signOut: vi.fn() }));
vi.mock("@/lib/api", async (original) => ({
  ...(await original<typeof import("@/lib/api")>()),
  browserApi: () => ({ get, post, put }),
}));
vi.mock("@/lib/use-workspace", () => ({
  useWorkspace: () => ({ id: "w-1", error: null, all: [{ id: "w-1", name: "Sam", own: true }] }),
  useWorkspaceLink: () => (href: string) => href,
}));
vi.mock("@/lib/wallet", async (original) => ({
  ...(await original<typeof import("@/lib/wallet")>()),
  useWallet: () => ({ own: true, again: () => {} }),
}));

import { SendPage } from "@/components/balance/send";

const WALLET = "/api/v1/provide/earnings/wallet";
const none: OwnerWallet = { network: "devnet", connects_ping: true, wallet: null };
const has: OwnerWallet = {
  ...none,
  wallet: {
    id: "7",
    address: "7cVfgArCheMR6Cs4t6vz5rfnqd56vZq4ndaBrY5xhcpb",
    set_at: "2026-12-26T06:00:00Z",
    usable_at: "2026-12-26T06:10:00Z",
    usable: true,
    ping: true,
  },
};
const asks = (state: PingAsk["state"]) =>
  ({ id: "a-1", state, link: "https://example.com/pay?code=1", expires_at: new Date(Date.now() + 600_000).toISOString(), address: has.wallet!.address }) as PingAsk;

let mine: OwnerWallet;
let asked: PingAsk;
const later = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));
/** He presses when the button takes a press: one that has only just come waits a moment. */
const press = async (name: string | RegExp) => {
  if (screen.getByRole("button", { name }).hasAttribute("disabled")) await later(MOMENT);
  fireEvent.click(screen.getByRole("button", { name }));
  await later(0);
};
const heading = () => screen.getByRole("heading", { level: 1 });

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  sessionStorage.clear();
  mine = none;
  asked = asks("waiting");
  get.mockImplementation(async (path: string) => {
    if (path === WALLET) return mine;
    if (path.startsWith("/api/v1/customer/billing/sends")) {
      return { offered: true, least: "1000000000", most: "100000000000", waits: "0", today: "500000000000" };
    }
    return asked;
  });
  post.mockImplementation(async (path: string) => {
    if (path === `${WALLET}/connect`) return asked;
    mine = path.endsWith("/disconnect") ? none : has;
    return mine;
  });
});
afterEach(() => vi.useRealTimers());

it("connects a wallet, says so, and goes on with how many", async () => {
  render(<SendPage person="ada" />);
  await later(0);
  expect(heading()).toHaveTextContent("First you need a wallet.");
  expect(screen.queryByRole("textbox")).toBeNull();
  await press("Connect my Ping wallet");
  asked = asks("proven");
  await later(2_100);
  await press("Yes");

  expect(heading()).toHaveTextContent("Send to my wallet");
  expect(heading()).toHaveFocus();
  expect(screen.getAllByText(/connected/)).toHaveLength(1);
  expect(screen.getByText("Your wallet that ends in hcpb is connected.")).toBeVisible();
  const field = screen.getByLabelText("How many GRID?");
  fireEvent.change(field, { target: { value: "25" } });
  await press("Look at it once more");
  expect(heading()).toHaveTextContent("Is this right?");
  expect(heading()).toHaveFocus(); // what he looks at, and not the last button
  expect(screen.queryByText(/is connected\.$/)).toBeNull();
});

it("disconnects it on the same page, and says that too", async () => {
  mine = has;
  render(<SendPage person="ada" />);
  await later(0);
  expect(heading()).toHaveTextContent("Send to my wallet");
  fireEvent.click(within(screen.getByTestId("wallet")).getByText("Another wallet, or none"));
  await press(/^Disconnect/);
  await later(1_100);
  await press("Disconnect");
  expect(heading()).toHaveTextContent("First you need a wallet.");
  expect(screen.getByText("Your wallet is disconnected. Nothing more is sent to it.")).toBeVisible();
  expect(screen.getByRole("button", { name: "Connect my Ping wallet" })).toBeVisible();
});

it("says there too when what he earns did not go back into his balance", async () => {
  mine = has;
  put.mockRejectedValueOnce(new Error("no answer"));
  render(<SendPage person="ada" />);
  await later(0);
  fireEvent.click(within(screen.getByTestId("wallet")).getByText("Another wallet, or none"));
  await press(/^Disconnect/);
  await later(1_100);
  await press("Disconnect");
  expect(heading()).toHaveTextContent("First you need a wallet.");
  expect(
    screen.getByText(/^Your wallet is disconnected\. .* that now waits for your next wallet\.$/),
  ).toBeVisible();
});
