import "@testing-library/jest-dom/vitest";
import { act, cleanup, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import PaymentPage from "@/app/payment/page";
import * as api from "@/lib/api";
import { ApiError, type ApiClient } from "@/lib/api";

const session = vi.hoisted(() => ({ now: null as null | { user: { email: string } } }));
vi.mock("@/lib/auth", () => ({ auth: async () => session.now }));

afterEach(() => {
  cleanup();
  session.now = null;
});

const ORDER = "/balance?workspace=w&topup=0f0f0f0f-0000-4000-8000-000000000001";
/** What an address may look like, and the page of this website that it names. */
const ADDRESSES = [
  [ORDER, ORDER],
  [`https://iogrid.org${ORDER}`, ORDER],
  ["", "/balance"],
  ["https://other.example/", "/balance"],
  ["https://iogrid.org.other.example/x", "/balance"],
  ["https://iogrid.org@other.example/x", "/balance"],
  ["//other.example", "/balance"],
  ["///other.example", "/balance"],
  ["/\\other.example", "/balance"],
  ["\\\\other.example", "/balance"],
  ["/\t/other.example", "/balance"],
  ["/\n/other.example", "/balance"],
  ["/\r\\other.example", "/balance"],
  ["\t//other.example", "/balance"],
  ["/.//other.example", "/balance"],
  ["https://iogrid.org//other.example", "/balance"],
  ["javascript:alert(1)", "/balance"],
  // Encoded, they are letters in a path of this website.
  ["/%2F%2Fother.example", "/%2F%2Fother.example"],
  ["/%5Cother.example", "/%5Cother.example"],
  ["/%09/other.example", "/%09/other.example"],
] as const;

describe("back from a payment without a session", () => {
  it.each<[{ callbackUrl?: string | string[] }, string]>([
    [{}, "/balance"],
    [{ callbackUrl: [ORDER, "/x"] }, "/balance"],
    ...ADDRESSES.map(([callbackUrl, back]): [{ callbackUrl: string }, string] => [{ callbackUrl }, back]),
  ])("speaks about the payment and leads to the sign-in: %j", async (searchParams, back) => {
    render(await PaymentPage({ searchParams: Promise.resolve(searchParams) }));
    expect(screen.getByRole("heading", { level: 1, name: "If you have paid, your payment is with Ping." })).toBeVisible();
    expect(screen.getByRole("status").closest("h1")).toBeNull(); // in it, the heading has no name in a browser
    expect(within(screen.getByRole("main")).getByRole("link", { name: "Sign in" })).toHaveAttribute(
      "href",
      `/in?${new URLSearchParams({ to: back })}`,
    );
    expect(screen.getByRole("main")).not.toHaveTextContent(/beta|invit/i);
  });

  it.each(ADDRESSES)("goes straight on for whoever is signed in by now: %j", async (callbackUrl, to) => {
    session.now = { user: { email: "person@example.com" } };
    const gone: unknown = await PaymentPage({ searchParams: Promise.resolve({ callbackUrl }) }).catch((e: unknown) => e);
    expect((gone as { digest: string }).digest).toContain(`;${to};`);
  });

  describe("with the order in its address", () => {
    const WORKSPACE = "22222222-2222-4222-8222-222222222222";
    const KNOWN = ORDER.replace("workspace=w", `workspace=${WORKSPACE}`);
    const get = vi.fn();
    const back = async (callbackUrl = KNOWN) => render(await PaymentPage({ searchParams: Promise.resolve({ callbackUrl }) }));
    const main = () => screen.getByRole("main");
    const passes = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));
    const order = (state: string) => ({ state, amount: "11000000000" });
    const OLD = "If you have paid, your payment is with Ping.";

    beforeEach(() => {
      vi.useFakeTimers();
      vi.spyOn(api, "browserApi").mockReturnValue({ get } as unknown as ApiClient);
    });
    afterEach(() => {
      vi.useRealTimers();
      vi.restoreAllMocks();
      get.mockReset();
    });

    it("says that the payment is being checked, and by itself that the GRID are there", async () => {
      get
        .mockResolvedValueOnce(order("waiting"))
        .mockRejectedValueOnce(new Error("Failed to fetch"))
        .mockResolvedValueOnce(order("checking"))
        .mockResolvedValue(order("added"));
      await back();
      expect(screen.getByRole("status")).toHaveTextContent("One moment, we look at your payment.");
      await passes(0);
      expect(get).toHaveBeenCalledWith(
        `/api/v1/payments/0f0f0f0f-0000-4000-8000-000000000001?workspace_id=${WORKSPACE}`,
      );
      expect(screen.getByRole("status")).toHaveTextContent("11 GRID are not paid yet, as far as we know.");
      expect(main()).toHaveTextContent("If you have not paid, nothing was charged.");
      await passes(4_000);
      expect(get).toHaveBeenCalledTimes(2);
      expect(screen.getByRole("status")).toHaveTextContent("11 GRID are not paid yet"); // no answer changes nothing
      await passes(5_200);
      expect(screen.getByRole("status")).toHaveTextContent("Your payment is still being checked.");
      expect(main()).toHaveTextContent("It is for 11 GRID. Do not pay again");
      expect(main()).not.toHaveTextContent("nothing was charged");
      await passes(6_760);
      expect(screen.getByRole("status")).toHaveTextContent("11 GRID are in your balance.");
      expect(main()).not.toHaveTextContent("nothing was charged");
      await passes(600_000);
      expect(get).toHaveBeenCalledTimes(4); // it is over
    });

    it.each(["expired", "given_up", "closed", "taken_back"])("says of one that is %s what it says of any", async (state) => {
      get.mockResolvedValue(order(state));
      await back();
      await passes(600_000);
      expect(main()).toHaveTextContent(OLD);
      expect(main()).not.toHaveTextContent("GRID are");
      expect(get).toHaveBeenCalledTimes(1);
    });

    it("says the same for an order that nobody knows as for an address without one, and never shows its ids", async () => {
      get.mockRejectedValue(new ApiError(404, "not_found", "there is no such payment"));
      await back();
      await passes(600_000);
      expect(get).toHaveBeenCalledTimes(1);
      const one = main().textContent;
      expect(one).toContain(OLD);
      expect(one).not.toMatch(/0f0f0f0f|22222222/);
      for (const address of ["/balance", ORDER, `/balance?workspace=${WORKSPACE}&topup=../x`]) {
        cleanup();
        await back(address);
        await passes(10_000);
        expect(main().textContent).toBe(one);
      }
      expect(get).toHaveBeenCalledTimes(1);
    });
  });
});
