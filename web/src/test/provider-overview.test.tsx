import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { ProvideOverview } from "@/app/provider/overview";
import type { ProviderDashboard } from "@/lib/types";

const dashboard: ProviderDashboard = {
  has_provider: true,
  providers: [],
  recent_events: [],
  state: {
    state: 1,
    usage: { bandwidthUsedBytesThisMonth: "5000000000" },
  } as unknown as ProviderDashboard["state"],
};

const earnings: { earned: object; paying_out?: object } = { earned: { builds: 2, amount: "7500000000" } };

vi.mock("@/lib/api", () => ({
  browserApi: () => ({
    get: async (path: string) =>
      path === "/api/v1/provide/dashboard"
        ? dashboard
        : earnings,
  }),
}));

describe("ProvideOverview", () => {
  it("shows the traffic of this month and no cap, because none is applied", async () => {
    const { container } = render(<ProvideOverview />);
    const label = await screen.findByText("Bandwidth used");
    expect(label.parentElement!.parentElement).toHaveTextContent("This month");
    expect(container).not.toHaveTextContent(/\bcaps?\b/i);
  });

  it.each([
    ["not open", undefined],
    ["open", { from: "1000000000", every_seconds: 600 }],
  ])("shows what is earned, and whether it is paid out: %s", async (_, rule) => {
    earnings.paying_out = rule;
    render(<ProvideOverview />);
    await screen.findByText("7.5 $GRID");
    const card = expect(screen.getByText("Earned").parentElement!.parentElement);
    card.toHaveTextContent("Your share of the builds.");
    (rule ? card.not : card).toHaveTextContent("Paying out is not open yet.");
    expect(screen.queryByText(/earnings this month|payouts/i)).toBeNull();
  });
});
