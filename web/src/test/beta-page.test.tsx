import "@testing-library/jest-dom/vitest";
import { render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";

import BetaPage from "@/app/beta/page";

vi.mock("@/components/marketing/marketing-shell", () => ({
  MarketingShell: ({ children }: { children: React.ReactNode }) => <>{children}</>,
}));

it.each([
  [{}, "/customer"],
  [{ callbackUrl: "/provider?tab=1" }, "/provider?tab=1"],
  [{ callbackUrl: "https://other.example/" }, "/customer"],
])("the page about the beta leads on to the sign-in: %j", async (searchParams, back) => {
  render(await BetaPage({ searchParams: Promise.resolve(searchParams) }));
  expect(screen.getByRole("link", { name: "Ask for an invitation" })).toBeInTheDocument();
  expect(screen.getByRole("link", { name: "I have an invitation: sign in" })).toHaveAttribute(
    "href",
    `/account?${new URLSearchParams({ callbackUrl: back })}`,
  );
});
