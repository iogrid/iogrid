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

vi.mock("@/lib/api", () => ({
  browserApi: () => ({
    get: async (path: string) =>
      path === "/api/v1/provide/dashboard"
        ? dashboard
        : { earned: { builds: 2, amount: "7500000000" } },
  }),
}));

describe("ProvideOverview", () => {
  it("shows the traffic of this month and no cap, because none is applied", async () => {
    const { container } = render(<ProvideOverview />);
    const label = await screen.findByText("Bandwidth used");
    expect(label.parentElement!.parentElement).toHaveTextContent("This month");
    expect(container).not.toHaveTextContent(/\bcaps?\b/i);
  });

  it("shows what is earned, and says that nothing is paid out yet", async () => {
    render(<ProvideOverview />);
    await screen.findByText("7.5 $GRID");
    expect(screen.getByText("Earned").parentElement!.parentElement).toHaveTextContent(
      "Paying out is not open yet.",
    );
    expect(screen.queryByText(/earnings this month|payouts/i)).toBeNull();
  });
});
