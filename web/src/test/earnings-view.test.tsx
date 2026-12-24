import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { EarningsView } from "@/app/provider/earnings/view";

/** The answer per path; none means that the server does not answer. */
let answers: Record<string, unknown>;
const asked: string[] = [];

vi.mock("@/lib/api", () => ({
  browserApi: () => ({
    get: async (url: string) => {
      const path = url.split("?")[0];
      asked.push(path);
      if (!(path in answers)) throw new Error("no answer");
      return answers[path];
    },
  }),
}));
vi.mock("sonner", () => ({ toast: { error: vi.fn() } }));

const grid = (n: number) => ({ currency: "GRID", micros: String(n * 1_000_000) });
const card = async (label: string) =>
  (await screen.findByText(label)).parentElement!.parentElement!;

beforeEach(() => {
  asked.length = 0;
  answers = {
    "/api/v1/provide/dashboard": { has_provider: true },
    "/api/v1/provide/earnings/summary": {
      summary: {
        totalEarned: grid(7),
        last30d: grid(2),
        pendingPayout: grid(3),
        settledGrid: grid(4),
        settledBuilds: "5",
        lifetimeWorkloads: "12",
      },
    },
    "/api/v1/provide/earnings": {
      summary: {
        totalEarned: grid(2),
        byWorkloadType: { WORKLOAD_TYPE_BANDWIDTH: grid(2) },
      },
    },
  };
});

describe("EarningsView", () => {
  it("shows what is recorded and says that paying out is not open yet", async () => {
    render(<EarningsView />);
    expect(await screen.findByText("Bandwidth")).toBeInTheDocument();
    expect(await card("Recorded so far")).toHaveTextContent(/7 \$GRID.*12 jobs/);
    expect(await card("Last 30 days")).toHaveTextContent(/2 \$GRID/);
    expect(await card("Recorded, not paid out")).toHaveTextContent(/3 \$GRID/);
    expect(await card("Sent in earlier tests")).toHaveTextContent(
      /4 \$GRID.*Test tokens for 5 builds/,
    );
    expect(screen.getByText("Paying out is not open yet.")).toBeInTheDocument();
  });

  it("draws no chart, names no date, and offers no way to be paid", async () => {
    const { container } = render(<EarningsView />);
    await screen.findByText("Bandwidth");
    expect(container.querySelector("svg")).toBeNull();
    expect(container).not.toHaveTextContent(
      new RegExp(`next payout|withdraw|payout method|${new Date().getFullYear()}`, "i"),
    );
    expect(screen.queryByRole("button")).toBeNull();
    expect(asked.sort()).toEqual(Object.keys(answers).sort());
  });

  it("shows a dash and not a zero when the server does not answer", async () => {
    answers = { "/api/v1/provide/dashboard": { has_provider: true } };
    const { container } = render(<EarningsView />);
    expect(await screen.findByText("The server did not answer.")).toBeInTheDocument();
    expect(await card("Recorded so far")).toHaveTextContent("—");
    expect(container).not.toHaveTextContent(/\d \$GRID/);
  });
});
