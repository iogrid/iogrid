/** The tokens of a workspace on /customer/billing. */
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Balance } from "@/app/customer/billing/balance";
import * as api from "@/lib/api";
import { type ApiClient } from "@/lib/api";
import { formatChange, formatGrid, formatPrice } from "@/lib/grid";

const WORKSPACE = "22222222-2222-4222-8222-222222222222";
const BOOKS = `/api/v1/customer/billing/balance?workspace_id=${WORKSPACE}`;
const NOW = `/api/v1/customer/credit?workspace_id=${WORKSPACE}`;
const books = vi.fn();
const now = vi.fn();
const get = vi.fn(async (path: string) => (path === BOOKS ? books() : path === NOW ? now() : Promise.reject(new Error(path))));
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
const show = (sells = true, moved = "") => <Balance workspace={WORKSPACE} moved={moved} sells={sells} />;
const passes = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));

beforeEach(() => {
  vi.spyOn(api, "browserApi").mockReturnValue({ get } as unknown as ApiClient);
  now.mockRejectedValue(new Error("503"));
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
  it("shows the tokens, and what came in and went out in plain words", async () => {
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
    expect(await screen.findByTestId("available")).toHaveTextContent("49.5 GRID");
    expect(screen.getByTestId("balance")).toHaveTextContent("Enough for 99 minutes of an iPhone build or an iPhone in the browser.");
    expect(screen.queryByTestId("held")).toBeNull();
    const lines = screen.getAllByTestId("line");
    for (const [i, name, amount] of [
      [0, "Phone in the browser, 3 minutes", "−1.5 GRID"],
      [1, "Given back for a phone in the browser", "+0.5 GRID"],
      [2, "Build, 1 minute", "−0.5 GRID"],
      [3, "Build, 20 minutes", "−10 GRID"],
      [4, "Given back for a build", "+2 GRID"],
      [5, "Payment given back to you", "−1 GRID"],
      [6, "Tokens bought with a test payment", "+10 GRID"],
      [7, "Tokens bought", "+49 GRID"],
      [8, "Credit from ioGrid", "+1 GRID"],
    ] as const) {
      expect(lines[i]).toHaveTextContent(name);
      expect(lines[i]).toHaveTextContent(amount);
    }
    expect(lines[7]).not.toHaveTextContent("test");
    expect(screen.queryByTestId("low")).toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.getByRole("link", { name: "Buy tokens" })).toHaveAttribute("href", "#buy");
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
    expect(screen.getByTestId("available")).toHaveTextContent("49.5 GRID");
    expect(screen.getByTestId("balance")).toHaveTextContent("Enough for 99 minutes");
    expect(screen.getByTestId("held")).toHaveTextContent("29.5 GRID of them are held for what runs now.");
    expect(screen.getByTestId("held")).not.toHaveTextContent("cannot be read");
    await passes(20_000);
    expect(screen.getByTestId("available")).toHaveTextContent("49 GRID");
    expect(screen.getByTestId("held")).toHaveTextContent("29 GRID of them");
    await passes(20_000);
    expect(screen.getByTestId("available")).toHaveTextContent("20 GRID");
    expect(screen.queryByTestId("held")).toBeNull();
  });

  it("says so when the minutes of what runs now cannot be read", async () => {
    books.mockResolvedValue(balance({ reserved: "30000000000" }));
    for (const no of [null, {}, { ...running(20n * GRID, 1), balance: "much" }, { ...running(20n * GRID, 1), available: undefined }]) {
      now.mockResolvedValue(no);
      const { unmount } = render(show());
      expect(await screen.findByTestId("available")).toHaveTextContent("79.5 GRID");
      expect(screen.getByTestId("held")).toHaveTextContent("30 GRID of them are held for what runs now.");
      expect(screen.getByTestId("held")).toHaveTextContent("Those minutes are not taken off yet");
      unmount();
    }
  });

  it("warns when little is left, and says when nothing can be used", async () => {
    books.mockResolvedValue(balance({ available: "1000000000", low: true }));
    const first = render(show(false));
    expect(await screen.findByTestId("low")).toHaveTextContent("Only a little is left.");
    expect(screen.getByTestId("balance")).toHaveTextContent("Enough for 2 minutes");
    expect(screen.queryByRole("link")).toBeNull(); // nothing is sold here
    first.unmount();

    books.mockResolvedValue(balance({ available: "1000000000", reserved: "30000000000", low: true }));
    const second = render(show());
    expect(await screen.findByTestId("low")).toHaveTextContent("Little of it is free for something new.");
    second.unmount();

    books.mockResolvedValue(balance({ frozen: true, low: true }));
    render(show());
    expect(await screen.findByRole("alert")).toHaveTextContent("These tokens cannot be used right now");
    expect(screen.queryByTestId("low")).toBeNull();
  });

  it("shows less than nothing after a payment was given back", async () => {
    books.mockResolvedValue(balance({ available: "-10500000000", low: true }));
    render(show());
    expect(await screen.findByTestId("available")).toHaveTextContent("−10.5 GRID");
    expect(screen.getByTestId("balance")).toHaveTextContent("The next tokens you buy fill this up first.");
    expect(screen.queryByTestId("low")).toBeNull();
  });

  it("is friendly to somebody who has never had a token", async () => {
    books.mockResolvedValue(balance({ available: "0", low: true, lines: [] }));
    render(show());
    expect(await screen.findByTestId("available")).toHaveTextContent("0 GRID");
    expect(screen.getByTestId("balance")).toHaveTextContent("There are no tokens here yet.");
    expect(screen.queryByTestId("low")).toBeNull();
    expect(screen.queryByRole("list")).toBeNull();
  });

  it("never shows a wrong number for an answer that is no balance", async () => {
    for (const no of [null, {}, balance({ available: undefined }), balance({ reserved: "-1" }), balance({ lines: null })]) {
      books.mockResolvedValue(no);
      const { unmount } = render(show());
      expect(await screen.findByRole("alert")).toHaveTextContent("Your balance cannot be read right now.");
      expect(screen.queryByTestId("available")).toBeNull();
      unmount();
    }
    books.mockRejectedValueOnce(new Error("Failed to fetch")).mockResolvedValue(balance());
    render(show());
    fireEvent.click(await screen.findByRole("button", { name: "Try again" }));
    expect(await screen.findByTestId("available")).toHaveTextContent("49.5 GRID");
  });

  it("follows what a build has used, and a purchase at once", async () => {
    vi.useFakeTimers();
    books
      .mockResolvedValueOnce(balance())
      .mockResolvedValueOnce(balance({ available: "49000000000" }))
      .mockRejectedValueOnce(new Error("Failed to fetch"))
      .mockResolvedValue(balance({ available: "99000000000" }));
    const { rerender } = render(show(true, "a"));
    await passes(0);
    expect(screen.getByTestId("available")).toHaveTextContent("49.5 GRID");
    await passes(20_000);
    expect(screen.getByTestId("available")).toHaveTextContent("49 GRID");
    await passes(20_000);
    expect(screen.getByTestId("available")).toHaveTextContent("49 GRID");
    expect(screen.getByText(/These numbers are not the newest/)).toBeInTheDocument();
    rerender(show(true, "b"));
    await passes(0);
    expect(screen.getByTestId("available")).toHaveTextContent("99 GRID");
    expect(screen.queryByText(/not the newest/)).toBeNull();
    expect(books).toHaveBeenCalledTimes(4);

    // Nobody looks at it: nothing is asked.
    vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
    await passes(200_000);
    expect(books).toHaveBeenCalledTimes(4);
    expect(now).toHaveBeenCalledTimes(4);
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
