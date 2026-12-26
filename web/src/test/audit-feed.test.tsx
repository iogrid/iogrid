import { afterEach, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { AuditFeed } from "@/app/provider/audit/feed";

const event = (id: string, transition: string, minutesAgo: number) => ({
  id: { value: id },
  kind: "EVENT_KIND_SCHEDULER_TRANSITION",
  occurredAt: new Date(Date.now() - minutesAgo * 60_000).toISOString(),
  metadata: { transition, trusted: "true" },
});

vi.mock("@/lib/api", () => ({
  browserApi: () => ({
    get: async () => ({
      has_provider: true,
      recent_events: [event("e2", "build_trust", 5), event("e1", "paired", 60)],
    }),
  }),
}));
vi.mock("@/lib/sse", () => ({
  useSSE: () => ({
    events: [
      { ...event("e2", "build_trust", 5), occurredAtMs: Date.now() - 300_000 },
      { ...event("e3", "deactivated", 0), occurredAtMs: Date.now() },
    ],
    status: "open",
  }),
}));

afterEach(cleanup);

it("shows the events from before the page was opened too, each once, the newest first", async () => {
  render(<AuditFeed />);
  await screen.findByText("It was added to your account.");
  const said = () => screen.getAllByTestId("audit-event-body").map((e) => e.textContent);
  expect(said()).toEqual([
    "iogrid has stopped it.",
    "iogrid lets it build private apps too.",
    "It was added to your account.",
  ]);
  fireEvent.click(screen.getByRole("tab", { name: "Last 30 min" }));
  expect(said()).toHaveLength(2);
});
