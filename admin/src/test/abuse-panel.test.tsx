/** The rules, and that the time of each is read: gateway-bff writes it as `{seconds, nanos}` and not as a text (#304). */
import "@testing-library/jest-dom/vitest";

import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { AbusePanel } from "@/app/abuse/panel";
import * as api from "@/lib/api";
import type { ApiClient } from "@/lib/api";
import type { ListFiltersResponse } from "@/lib/types";

const days = (n: number) => Math.floor(Date.now() / 1000) - n * 86_400;
const rules: ListFiltersResponse = {
  ruleset_hash: "deadbeef",
  rules: [
    // The lists of others come without a time.
    { id: "rep.phishtank", slug: "rep.phishtank", description: "external reputation feed (enabled)", version: "1" },
    { id: "ports.default", slug: "ports.default", description: "Outbound port allow/deny policy", version: "1", last_updated_at: { seconds: days(5), nanos: 0 } },
    { id: "domains.banking", slug: "domains.banking", description: "Banking-domain block (KYC-only)", version: "2", last_updated_at: { seconds: String(days(9)), nanos: 250000000 } },
  ],
};
const get = vi.fn();
beforeEach(() => {
  vi.spyOn(api, "browserApi").mockReturnValue({ get } as unknown as ApiClient);
});
afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  get.mockReset();
});

it("says what each rule is and when it changed, and makes nothing up where that is not known", async () => {
  get.mockResolvedValue(rules);
  const { container } = render(<AbusePanel />);
  expect(await screen.findByRole("heading", { name: "3 rules" })).toBeInTheDocument();
  expect(screen.getAllByTestId("rule").map((r) => r.textContent)).toEqual([
    "external reputation feed (enabled)rep.phishtank, version 1. When it changed is not known.",
    "Outbound port allow/deny policyports.default, version 1. Changed 5 days ago.",
    "Banking-domain block (KYC-only)domains.banking, version 2. Changed 9 days ago.",
  ]);
  expect(container.textContent).not.toContain("[object Object]");
});

it("tells no rule from no answer", async () => {
  get.mockResolvedValue({});
  render(<AbusePanel />);
  expect(await screen.findByText("There is no rule now, so nothing is blocked.")).toBeInTheDocument();
  cleanup();
  get.mockRejectedValue(new Error("antiabuse-svc does not answer"));
  render(<AbusePanel />);
  expect(await screen.findByRole("alert")).toHaveTextContent("The rules could not be loaded: antiabuse-svc does not answer");
  expect(screen.queryByText(/nothing is blocked/)).toBeNull();
});
