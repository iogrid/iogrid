/** What a workspace has, and what came and went, on /balance. */
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Balance } from "@/components/balance/balance";
import type { TopUp } from "@/components/balance/shop";
import { WALLET } from "@/components/wallet/ping-wallet";
import * as api from "@/lib/api";
import { type ApiClient } from "@/lib/api";
import { formatChange, formatGrid, formatPrice } from "@/lib/grid";
import { WalletProvider } from "@/lib/wallet";
import { withHome } from "./home-answer";

const WORKSPACE = "22222222-2222-4222-8222-222222222222";
vi.mock("@/lib/use-workspace", () => ({
  useWorkspace: () => ({ id: WORKSPACE, error: null, all: [] }),
  useWorkspaceLink: () => (href: string) => href,
}));
vi.mock("next/navigation", () => ({ useRouter: () => ({ replace: vi.fn() }), useSearchParams: () => new URLSearchParams() }));
const BOOKS = `/api/v1/customer/billing/balance?workspace_id=${WORKSPACE}`;
const NOW = `/api/v1/customer/credit?workspace_id=${WORKSPACE}`;
const SHOP = `/api/v1/customer/billing/topups?workspace_id=${WORKSPACE}`;
const books = vi.fn();
const now = vi.fn();
let sells: boolean;
let topups: TopUp[];
/** He can connect a wallet, so what he has can be sent there. */
let connects: boolean;
const shop = () => ({
  sells,
  broken: false,
  test: false,
  label: "ioGrid balance 2222-2222",
  unit: "1000000000",
  unit_price: 8,
  currency: "USD",
  unit_minutes: 2,
  min_units: 10,
  max_units: 1000,
  topups,
});
const get = vi.fn(async (path: string) =>
  path === BOOKS ? books() : path === NOW ? now() : path.startsWith(SHOP) ? shop()
  : path === WALLET && connects ? { network: "mainnet-beta", wallet: null, connects_ping: true }
  : Promise.reject(new Error(path)),
);
const at = "2026-12-25T10:00:00Z";
const GRID = 1_000_000_000n;
const balance = (more: object = {}) => ({
  available: "49500000000",
  reserved: "0",
  frozen: false,
  price_per_minute: "500000000",
  low: false,
  lines: [{ id: 1, at, kind: "grant", amount: "50000000000" }],
  ...more,
});
/** 30 GRID are held, and so many minutes of them are used. */
const running = (available: bigint, used: number) => ({
  balance: String(available + 30n * GRID - (BigInt(used) * GRID) / 2n),
  available: String(available),
  reserved: String(30n * GRID),
  used: String((BigInt(used) * GRID) / 2n),
  frozen: false,
});
const show = () => (
  <WalletProvider>
    <Balance />
  </WalletProvider>
);
const has = (number: string) => expect(screen.getByTestId("available").textContent).toBe(number);
/** One line for each line of the history, the newest first. */
const lines = () =>
  within(screen.getByTestId("history"))
    .queryAllByRole("listitem")
    .map((l) => l.textContent!.replace(/\s/g, " ").replace(/^Then you had −?[\d.,]+/, ""));
const passes = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));

beforeEach(() => {
  vi.spyOn(api, "browserApi").mockReturnValue({ get: withHome(get) } as unknown as ApiClient);
  now.mockRejectedValue(new Error("503"));
  sells = true;
  topups = [];
  connects = false;
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.restoreAllMocks();
  get.mockClear();
  books.mockReset();
  now.mockReset();
});

describe("the balance", () => {
  it("shows what there is, and what came in and went out in plain words", async () => {
    books.mockResolvedValue(
      balance({
        lines: [
          { id: 8, at, kind: "close", amount: "-1500000000", minutes: 3, phone: true },
          { id: 7, at, kind: "refund", amount: "500000000", phone: true },
          { id: 6, at, kind: "close", amount: "-500000000", minutes: 1 },
          { id: 5, at, kind: "close", amount: "-10000000000", minutes: 20 },
          { id: 4, at, kind: "refund", amount: "2000000000" },
          { id: 3, at, kind: "takeback", amount: "-1000000000" },
          { id: 2, at, kind: "topup", amount: "10000000000", test: true },
          { id: 1, at, kind: "topup", amount: "49000000000" },
          { id: 0, at, kind: "grant", amount: "1000000000" },
        ],
      }),
    );
    render(show());
    expect(await screen.findByTestId("available")).toHaveTextContent(/^49\.5$/);
    expect(screen.getByTestId("balance")).toHaveTextContent("GRID, yours to use");
    expect(screen.queryByTestId("held")).toBeNull();
    expect(lines()).toEqual([
      expect.stringMatching(/^A phoneOpen for 3 minutes\..*−1\.5$/),
      expect.stringMatching(/^A phoneGiven back to you\..*\+0\.5/),
      expect.stringMatching(/^An appBuilt for one minute\..*−0\.5$/),
      expect.stringMatching(/^An appBuilt for 20 minutes\..*−10$/),
      expect.stringMatching(/^An appGiven back to you\..*\+2/),
      expect.stringMatching(/^Money backYou got this payment back\..*−1$/),
      expect.stringMatching(/^BoughtPaid with Ping\..*\+10/),
      expect.stringMatching(/^BoughtPaid with Ping\..*\+49/),
      expect.stringMatching(/^A presentFrom ioGrid\..*\+1/),
    ]);
    // What was paid is a test payment, said once for the page.
    expect(screen.getAllByText(/Test money/)).toHaveLength(1);
    expect(screen.queryByTestId("low")).toBeNull();
  });

  it("goes down by itself while a phone runs", async () => {
    vi.useFakeTimers();
    books.mockResolvedValue(balance({ available: "20000000000", reserved: "30000000000" }));
    now
      .mockResolvedValueOnce(running(20n * GRID, 1))
      .mockResolvedValueOnce(running(20n * GRID, 2))
      .mockResolvedValue(running(20n * GRID, 60));
    render(show());
    await passes(0);
    has("49.5");
    expect(screen.getByTestId("held")).toHaveTextContent("29.5 GRID of them are set aside for what is open now. They are still yours");
    expect(screen.getByTestId("held")).not.toHaveTextContent("cannot be read");
    await passes(20_000);
    has("49");
    expect(screen.getByTestId("held")).toHaveTextContent("29 GRID of them");
    await passes(20_000);
    has("20");
    expect(screen.queryByTestId("held")).toBeNull();
  });

  it("is read again at once when the page is seen again", async () => {
    vi.useFakeTimers();
    books.mockResolvedValue(balance({ available: "20000000000", reserved: "30000000000" }));
    now.mockResolvedValue(running(20n * GRID, 1));
    render(show());
    await passes(0);
    expect(screen.getByTestId("held")).toHaveTextContent("29.5 GRID");
    // His phone has ended, and both services say so.
    const rest = String((99n * GRID) / 2n);
    books.mockResolvedValue(balance({ available: rest }));
    now.mockResolvedValue({ balance: rest, available: rest, reserved: "0", used: "0", frozen: false });
    fireEvent(document, new Event("visibilitychange"));
    await passes(0);
    expect(screen.queryByTestId("held")).toBeNull();
    // And from here on once every 20 seconds, not twice.
    const asked = now.mock.calls.length;
    await passes(20_000);
    expect(now.mock.calls.length).toBe(asked + 1);
  });

  it("has a line for each that runs, so that the lines come to the balance", async () => {
    books.mockResolvedValue(balance({ available: "20000000000", reserved: "30000000000" }));
    now.mockResolvedValue({
      ...running(20n * GRID, 5),
      runs: [
        { build_id: "a", phone: true, since: at, minutes: 3, amount: "1500000000" },
        { build_id: "b", since: "2026-01-02T10:00:00Z", minutes: 2, amount: "1000000000" },
      ],
    });
    render(show());
    expect(await screen.findByTestId("available")).toHaveTextContent(/^47\.5$/);
    // Above what is booked: +50, and 50 less 1.5 less 1 is what the balance says.
    expect(lines()).toEqual([
      expect.stringMatching(/^A phoneOpen for 3 minutes so far\. Now.*−1\.5$/),
      expect.stringMatching(/^An appBeing built for 2 minutes so far\. Now.*−1$/),
      expect.stringMatching(/^A present.*\+50/),
    ]);
  });

  it("has that line also when nothing was booked yet", async () => {
    books.mockResolvedValue(balance({ available: "20000000000", reserved: "30000000000", lines: [] }));
    now.mockResolvedValue({ ...running(20n * GRID, 1), runs: [{ build_id: "a", phone: true, since: at, minutes: 1, amount: "500000000" }] });
    render(show());
    await screen.findByTestId("available");
    expect(lines()).toEqual([expect.stringMatching(/^A phoneOpen for one minute so far\./)]);
  });

  it("asks again at once when something was booked between the two answers, and only once", async () => {
    const before = balance({ available: "20000000000", reserved: "30000000000" });
    const run = { build_id: "a", phone: true, since: at, minutes: 5, amount: "2500000000" };
    const ended = { id: 2, at, kind: "close", amount: "-2500000000", minutes: 5, phone: true };
    books.mockResolvedValueOnce(balance({ available: "47500000000", lines: [ended, ...before.lines] })).mockResolvedValue(
      balance({ available: "47500000000", lines: [ended, ...before.lines] }),
    );
    now.mockResolvedValueOnce({ ...running(20n * GRID, 5), runs: [run] }).mockResolvedValue({ balance: "47500000000", available: "47500000000", reserved: "0", used: "0", frozen: false });
    const first = render(show());
    expect(await screen.findByTestId("available")).toHaveTextContent(/^47\.5$/);
    expect(lines()).toHaveLength(2);
    expect(lines().join()).not.toContain("so far");
    expect(now).toHaveBeenCalledTimes(2);
    first.unmount();

    now.mockResolvedValue({ ...running(20n * GRID, 5), runs: [run] });
    render(show());
    expect(await screen.findByText(/so far\./)).toBeVisible();
    expect(now).toHaveBeenCalledTimes(4);
  });

  it("says so when the minutes of what runs now cannot be read", async () => {
    books.mockResolvedValue(balance({ reserved: "30000000000" }));
    for (const no of [null, {}, { ...running(20n * GRID, 1), balance: "much" }, { ...running(20n * GRID, 1), available: undefined }]) {
      now.mockResolvedValue(no);
      const { unmount } = render(show());
      expect(await screen.findByTestId("available")).toHaveTextContent(/^79\.5$/);
      expect(screen.getByTestId("held")).toHaveTextContent("30 GRID of them are set aside for what is open now.");
      expect(screen.getByTestId("held")).toHaveTextContent("Its minutes are not taken off yet");
      unmount();
    }
  });

  it("warns only while something runs that soon has no tokens left", async () => {
    // A small first purchase, nothing runs: what he has, and no warning.
    books.mockResolvedValue(balance({ available: "10000000000", low: true }));
    const first = render(show());
    expect(await screen.findByTestId("available")).toHaveTextContent(/^10$/);
    expect(screen.queryByTestId("low")).toBeNull();
    first.unmount();

    // A phone runs with everything he has. Then it is nearly over.
    for (const [left, says] of [
      ["15000000000", null],
      ["14500000000", "Your GRID are enough for 29 minutes more."],
      ["500000000", "Your GRID are enough for 1 minute more."],
      ["400000000", "Your GRID are nearly used up."],
    ] as const) {
      books.mockResolvedValue(balance({ available: "0", reserved: left, low: true }));
      const { unmount } = render(show());
      await screen.findByTestId("available");
      if (says) {
        expect(screen.getByTestId("low")).toHaveTextContent(`${says} A phone is paused when they are used up`);
        expect(screen.getByRole("link", { name: "Buy GRID" })).toHaveAttribute("href", "/balance/buy");
      } else {
        expect(screen.queryByTestId("low")).toBeNull();
      }
      unmount();
    }

    // Nothing is sold here: no way that leads nowhere.
    sells = false;
    books.mockResolvedValue(balance({ available: "0", reserved: "400000000", low: true }));
    render(show());
    expect(await screen.findByTestId("low")).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Buy GRID" })).toBeNull();
  });

  it("says when nothing can be used", async () => {
    connects = true;
    books.mockResolvedValue(balance());
    const { unmount } = render(show());
    expect(await screen.findByRole("link", { name: /^Send/ })).toBeInTheDocument();
    unmount();

    get.mockClear();
    books.mockResolvedValue(balance({ frozen: true, low: true }));
    render(show());
    expect(await screen.findByRole("alert")).toHaveTextContent("Your GRID cannot be used right now. Write to us, and we tell you why.");
    expect(screen.getByRole("link", { name: "Write to us" })).toHaveAttribute("href", "/help");
    expect(screen.queryByTestId("low")).toBeNull();
    expect(screen.queryByRole("link", { name: "Buy GRID" })).toBeNull();
    // Nor does a way lead to a sending that is refused, once his wallet has answered too.
    await waitFor(() => expect(get).toHaveBeenCalledWith(WALLET));
    await act(async () => {});
    expect(screen.queryByRole("link", { name: /^Send/ })).toBeNull();
    expect(document.body).not.toHaveTextContent("yours to use");
  });

  it("says why a month that is shown in part has no file", async () => {
    vi.setSystemTime(new Date(2026, 11, 27, 12)); // a month of another year is named with its year
    const lines = Array.from({ length: 50 }, (_, i) => ({
      id: 100 - i,
      at: new Date(Date.parse(at) - i * 60_000).toISOString(),
      kind: "close",
      amount: String(-GRID),
      minutes: 2,
      phone: true,
    }));
    books.mockResolvedValue(balance({ lines }));
    render(show());
    fireEvent.click(await screen.findByRole("button", { name: "Show older ones" }));
    expect(screen.getByTestId("cut")).toHaveTextContent(
      "Only the newest 50 of each kind are shown, so December has no file here. The number above has all of it.",
    );
    expect(screen.queryByRole("button", { name: /Save/ })).toBeNull();
  });

  it("says what is missing after a payment was given back", async () => {
    books.mockResolvedValue(balance({ available: "-10500000000", low: true }));
    render(show());
    await screen.findByText(/A payment was given back/);
    expect(screen.getByTestId("balance")).toHaveTextContent(
      "A payment was given back after its GRID were used. The next 10.5 GRID you buy fill this up first.",
    );
    expect(screen.queryByTestId("available")).toBeNull();
    expect(screen.queryByTestId("low")).toBeNull();
    expect(screen.getByRole("link", { name: "Buy GRID" })).toBeInTheDocument();
  });

  it("is friendly to somebody who has never had any", async () => {
    books.mockResolvedValue(balance({ available: "0", low: true, lines: [] }));
    render(show());
    expect(await screen.findByTestId("available")).toHaveTextContent(/^0$/);
    expect(screen.getByTestId("history")).toHaveTextContent(
      "Nothing yet. The first line comes when you buy GRID, or when a Mac of yours earns.",
    );
    expect(screen.getByRole("link", { name: "Buy GRID" })).toHaveAttribute("href", "/balance/buy");
    expect(screen.queryByTestId("low")).toBeNull();
    expect(lines()).toEqual([]);
  });

  it("never shows a wrong number for an answer that is no balance, and comes back by itself", async () => {
    vi.useFakeTimers();
    for (const no of [null, {}, balance({ available: undefined }), balance({ reserved: "-1" }), balance({ lines: null })]) {
      books.mockResolvedValue(no);
      const { unmount } = render(show());
      await passes(0);
      expect(screen.getByRole("alert")).toHaveTextContent("Your balance does not answer right now. Your GRID are safe, and we ask again.");
      expect(screen.queryByTestId("available")).toBeNull();
      unmount();
    }
    books.mockRejectedValueOnce(new Error("Failed to fetch")).mockResolvedValue(balance());
    render(show());
    await passes(0);
    expect(screen.queryByTestId("available")).toBeNull();
    await passes(20_000);
    has("49.5");
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("follows what a build has used", async () => {
    vi.useFakeTimers();
    books
      .mockResolvedValueOnce(balance())
      .mockResolvedValueOnce(balance({ available: "49000000000" }))
      .mockRejectedValueOnce(new Error("Failed to fetch"))
      .mockResolvedValue(balance({ available: "48000000000" }));
    render(show());
    await passes(0);
    has("49.5");
    await passes(20_000);
    has("49");
    await passes(20_000);
    has("49");
    expect(screen.getByText(/We cannot reach ioGrid right now, and try again\./)).toBeInTheDocument();
    await passes(20_000);
    has("48");
    expect(screen.queryByText(/We cannot reach ioGrid/)).toBeNull();
    expect(books).toHaveBeenCalledTimes(4);

    // Nobody looks at it: nothing is asked.
    vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
    await passes(200_000);
    expect(books).toHaveBeenCalledTimes(4);
    expect(now).toHaveBeenCalledTimes(4);
  });

  it("has a purchase as soon as the shop says that it is here", async () => {
    vi.useFakeTimers();
    const order: TopUp = {
      id: "33333333-3333-4333-8333-333333333333",
      units: 50,
      amount: "50000000000",
      price: 400,
      currency: "USD",
      state: "checking",
      added: "0",
      taken_back: "0",
      created_at: new Date().toISOString(),
    };
    topups = [order];
    books.mockResolvedValue(balance());
    render(show());
    await passes(0);
    has("49.5");
    topups = [{ ...order, state: "added", added: order.amount }];
    books.mockResolvedValue(balance({ available: "99500000000" }));
    // Sooner than the balance would be asked by itself.
    await passes(10_000);
    has("99.5");
  });
});

it("amounts are exact", async () => {
  await waitFor(() => expect(formatGrid("999999999999999999")).toBe("999,999,999.999999999 GRID"));
  expect(formatGrid("0")).toBe("0 GRID");
  expect(formatGrid("-500000000")).toBe("−0.5 GRID");
  expect(formatChange("10000000000")).toBe("+10 GRID");
  expect(formatChange("-1")).toBe("−0.000000001 GRID");
  expect(formatPrice(80, "USD")).toBe("$0.80");
  expect(formatPrice(8000, "USD")).toBe("$80.00");
});
