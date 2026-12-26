import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { CustomerOverview as Overview } from "@/app/customer/overview";
import { UsageView } from "@/app/customer/usage/view";
import type { UsageRow } from "@/lib/types";
import { WalletProvider } from "@/lib/wallet";

const CustomerOverview = () => (
  <WalletProvider>
    <Overview />
  </WalletProvider>
);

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
let phones: { state: string }[] | null;
let available: string | null;

const answer = async (path: string) => {
  if (path.includes("/customer/usage?")) return { rows };
  if (path.includes("/customer/phones?") && phones) return { phones, platforms: ["ios"] };
  if (path.includes("/billing/balance?") && available) {
    return { available, reserved: "0", frozen: false, price_per_minute: "500000000", low: false, lines: [] };
  }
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
    phones = [];
    available = "0";
    rows = [row({ buildMinutes: "7" }), row({ buildMinutes: "3" })];
  });

  it("begins with the phones and the tokens", async () => {
    const at = "workspace=18c9fd5d-0000-4000-8000-000000000001";
    phones = [{ state: "running" }, { state: "paused" }, { state: "deleted" }];
    available = "49500000000";
    const has = render(<CustomerOverview />);
    const start = has.container.querySelector("[data-testid=customer-dashboard]")!.firstElementChild!;
    expect(start).toHaveAttribute("data-testid", "start");
    expect(await screen.findByRole("link", { name: "Tokens and payments" })).toHaveAttribute("href", `/customer/billing?${at}`);
    await waitFor(() => expect(start).toHaveTextContent("Enough for 99 minutes"));
    expect(start).toHaveTextContent("49.5 GRID");
    expect(start).toHaveTextContent("2 phones1 phone open now.");
    expect(screen.getByRole("link", { name: "Open a phone" })).toHaveAttribute("href", `/customer/phones?${at}`);
    has.unmount();

    phones = [];
    available = "0";
    const none = render(<CustomerOverview />);
    expect(await screen.findByRole("link", { name: "Buy tokens" })).toHaveAttribute("href", `/customer/billing?${at}`);
    expect(screen.getByTestId("start")).toHaveTextContent("No phone yet");
    expect(screen.queryByRole("link", { name: "Open a phone" })).toBeNull();
    none.unmount();

    // Neither can be read: the ways are there, and no number is made up.
    phones = available = null;
    render(<CustomerOverview />);
    expect(await screen.findByText(/Your balance cannot be read right now/)).toBeInTheDocument();
    expect(screen.getByTestId("start")).not.toHaveTextContent("GRID");
    expect(screen.getByRole("link", { name: "Open a phone" })).toBeInTheDocument();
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

  it("shows the same on the first page", async () => {
    render(<CustomerOverview />);
    await waitFor(async () => expect(await card("Minutes this month")).toHaveTextContent("10 min"));
    expect(screen.getByText("iPhones and iPhone builds").parentElement).toHaveTextContent("10 min");
    expect(screen.queryByText(/^cost/i)).toBeNull();
    expect(screen.queryByText(/\$/)).toBeNull();
    expect(screen.getByRole("link", { name: /^Wallet/ })).toHaveTextContent("Your tokens");
  });
});
