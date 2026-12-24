import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { ScheduleEditor } from "@/app/provider/schedule/editor";

vi.mock("sonner", () => ({ toast: { error: vi.fn(), success: vi.fn() } }));

// One for all tests: the page's client keeps the fetch that it finds first.
let stored: Record<string, number>;
const fetch = vi.fn(async (_url: string, _init?: RequestInit) =>
  Response.json({ has_provider: true, config: { providerId: { value: "p-1" }, caps: stored } }),
);
vi.stubGlobal("fetch", fetch);

beforeEach(() => {
  fetch.mockClear();
});
afterEach(cleanup);

const sent = () => fetch.mock.calls.find(([, init]) => init?.method === "POST")?.[1]?.body;

/** Opens the page with these caps in store and saves. */
async function openAndSave(caps: Record<string, number>) {
  stored = caps;
  render(<ScheduleEditor />);
  fireEvent.submit(await screen.findByTestId("schedule-form"));
}

// The words come from the page, not from zod, so a new version of zod does not change them.
it.each([
  ["cpuCapPercent", "CPU cap", 100.5, "100"],
  ["cpuCapPercent", "CPU cap", 50.5, "100"],
  ["cpuCapPercent", "CPU cap", -0.5, "100"],
  ["memoryCapPercent", "Memory cap", 101, "100"],
  ["memoryCapPercent", "Memory cap", -1, "100"],
  ["memoryCapPercent", "Memory cap", 1e20, "100"],
  ["bandwidthCapGbPerMonth", "Bandwidth per month", 100_001, "100,000"],
])("a stored %s (%s) of %d says what is allowed, and is not sent", async (name, label, value, most) => {
  await openAndSave({ [name]: value });
  const words = await screen.findByText(/whole number/);
  expect(words.textContent).toBe(`Choose a whole number from 0 to ${most}.`);
  expect(words.parentElement!.textContent).toContain(label);
  expect(sent()).toBeUndefined();
});

it("sends caps that are allowed, the smallest and the largest too", async () => {
  const caps = {
    bandwidthCapGbPerMonth: 100_000,
    cpuCapPercent: 0,
    memoryCapPercent: 100,
    gpuCapPercentWhenIdle: 1,
    gpuCapPercentWhenActive: 99,
  };
  await openAndSave(caps);
  await vi.waitFor(() => expect(sent()).toBeDefined());
  expect(JSON.parse(String(sent())).config.caps).toEqual(caps);
  expect(screen.queryByText(/whole number/)).toBeNull();
});
