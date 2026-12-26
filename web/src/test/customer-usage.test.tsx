import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { UsageView } from "@/app/customer/usage/view";
import type { UsageRow } from "@/lib/types";

const row = (part: Partial<UsageRow>): UsageRow => ({
  workloadType: "WORKLOAD_TYPE_IOS_BUILD" as UsageRow["workloadType"],
  bytes: "0",
  computeMillicpuSeconds: "0",
  buildMinutes: "0",
  costMicros: "0",
  bucketStart: "2026-12-26T08:00:00Z",
  ...part,
});

const traffic = row({
  workloadType: "WORKLOAD_TYPE_BANDWIDTH" as UsageRow["workloadType"],
  bytes: "2048",
  costMicros: "1500000",
});

let rows: UsageRow[];

const answer = async (path: string) => {
  if (path.includes("/customer/usage?")) return { rows };
  throw new Error(path);
};
vi.mock("@/lib/api", () => ({ ApiError: class extends Error {}, browserApi: () => ({ get: answer }) }));
vi.mock("@/lib/use-workspace", () => ({
  useWorkspace: () => ({ id: "18c9fd5d-0000-4000-8000-000000000001", error: null, all: [] }),
  useWorkspaceLink: () => (path: string) => path,
}));

afterEach(cleanup);

const card = async (label: string) =>
  (await screen.findByText(label)).parentElement!.parentElement!;

// The ledger holds what a build costs. A figure in dollars beside it, from the
// usage events, was wrong: it was always nothing.
describe("what a customer used", () => {
  beforeEach(() => {
    rows = [row({ buildMinutes: "7" }), row({ buildMinutes: "3" })];
  });

  it("shows the minutes of builds and no cost of them", async () => {
    render(<UsageView />);
    expect(await card("Minutes (last 30 days)")).toHaveTextContent("10 min");
    expect(screen.queryByText(/^cost/i)).toBeNull();
    expect(screen.queryByText(/\$/)).toBeNull();
  });

  it("has a line for each day, the newest first", async () => {
    rows.push(row({ buildMinutes: "5", bucketStart: "2026-12-24T23:00:00Z" }));
    const { container } = render(<UsageView />);
    await screen.findByRole("heading", { name: "Each day" });
    expect(screen.getAllByRole("listitem").map((l) => l.textContent)).toEqual(["Dec 2610 min", "Dec 245 min"]);
    expect([...container.querySelectorAll<HTMLElement>("li [aria-hidden]")].map((bar) => bar.style.width)).toEqual(["100%", "50%"]);
  });

  it("shows a cost for the rest only, and says so", async () => {
    rows.push(traffic);
    render(<UsageView />);
    expect(await card("Cost of data (last 30 days)")).toHaveTextContent("1.5");
    expect(await card("Minutes (last 30 days)")).toHaveTextContent("10 min");
  });
});
