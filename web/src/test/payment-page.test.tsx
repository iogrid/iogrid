import "@testing-library/jest-dom/vitest";
import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import PaymentPage from "@/app/payment/page";
import SignedOutPage from "@/app/signed-out/page";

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

  it("says the same whatever order stands in the address, for nobody is known here", async () => {
    render(await PaymentPage({ searchParams: Promise.resolve({ callbackUrl: ORDER }) }));
    const one = screen.getByRole("main").textContent;
    expect(one).not.toMatch(/0f0f0f0f|GRID|\$/);
    cleanup();
    render(await PaymentPage({ searchParams: Promise.resolve({}) }));
    expect(screen.getByRole("main").textContent).toBe(one);
  });
});

it("after the sign-out it says so, and leads back in", () => {
  render(<SignedOutPage />);
  expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("You are signed out.");
  expect(screen.getByRole("link", { name: "Sign in again" })).toHaveAttribute("href", "/account");
  expect(screen.getByRole("main")).not.toHaveTextContent(/beta|invit/i);
});
