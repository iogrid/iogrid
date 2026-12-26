import "@testing-library/jest-dom/vitest";
import { act, cleanup, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import PaymentPage from "@/app/payment/page";
import SignedOutPage from "@/app/signed-out/page";
import * as api from "@/lib/api";
import { ApiError, type ApiClient } from "@/lib/api";

vi.mock("@/components/marketing/marketing-shell", () => ({
  MarketingShell: ({ children }: { children: React.ReactNode }) => <main>{children}</main>,
}));

afterEach(cleanup);

const ORDER = "/customer/billing?workspace=w&topup=0f0f0f0f-0000-4000-8000-000000000001";

describe("back from a payment without a session", () => {
  it.each([
    [{ callbackUrl: ORDER }, ORDER],
    [{}, "/customer/billing"],
    [{ callbackUrl: "https://other.example/" }, "/customer/billing"],
    [{ callbackUrl: "//other.example" }, "/customer/billing"],
    [{ callbackUrl: "/\\other.example" }, "/customer/billing"],
  ])("speaks about the payment and leads to the sign-in: %j", async (searchParams, back) => {
    render(await PaymentPage({ searchParams: Promise.resolve(searchParams) }));
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Thank you.");
    expect(screen.getByRole("link", { name: "Sign in" })).toHaveAttribute(
      "href",
      `/account?${new URLSearchParams({ callbackUrl: back })}`,
    );
    expect(screen.getByRole("main")).not.toHaveTextContent(/beta|invit/i);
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

    it("says that the payment is being checked, and by itself that the tokens are there", async () => {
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
      expect(screen.getByRole("status")).toHaveTextContent(
        "Your payment for 11 GRID is still being checked. Please do not pay again.",
      );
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
      for (const address of ["/customer/billing", ORDER, `/customer/billing?workspace=${WORKSPACE}&topup=../x`]) {
        cleanup();
        await back(address);
        await passes(10_000);
        expect(main().textContent).toBe(one);
      }
      expect(get).toHaveBeenCalledTimes(1);
    });
  });
});

it("after the sign-out it says so, and leads back in", () => {
  render(<SignedOutPage />);
  expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("You are signed out.");
  expect(screen.getByRole("link", { name: "Sign in again" })).toHaveAttribute("href", "/account");
  expect(screen.getByRole("main")).not.toHaveTextContent(/beta|invit/i);
});
