/**
 * /customer/workloads: an iOS build enters only through build-gateway (#868), so
 * the form cannot send one. Old builds are still listed.
 */
import { describe, expect, it, vi, beforeEach } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";

import { WorkloadsPanel } from "@/app/customer/workloads/panel";

vi.mock("sonner", () => ({
  toast: { success: vi.fn(), error: vi.fn() },
}));

const apiGet = vi.fn();
const apiPost = vi.fn();
vi.mock("@/lib/api", () => ({
  browserApi: () => ({ get: apiGet, post: apiPost }),
}));

vi.mock("@/lib/use-workspace", () => ({ useWorkspace: () => ({ id: "ws1" }) }));

describe("WorkloadsPanel", () => {
  beforeEach(() => {
    apiGet.mockReset().mockResolvedValue({
      workloads: [{ id: "w1", type: "WORKLOAD_TYPE_IOS_BUILD", status: "SUCCEEDED" }],
    });
    apiPost.mockReset().mockResolvedValue({ workloadId: { value: "w2" } });
  });

  it("still lists and filters the iOS builds of before", async () => {
    render(<WorkloadsPanel />);
    fireEvent.change(screen.getByLabelText("Filter by type"), {
      target: { value: "WORKLOAD_TYPE_IOS_BUILD" },
    });
    const row = (await screen.findByText("SUCCEEDED")).closest("li")!;
    expect(within(row).getByText("iOS build")).toBeInTheDocument();
  });

  it("sends nothing but a request through the proxy", async () => {
    render(<WorkloadsPanel />);
    expect(screen.queryByLabelText("Type")).not.toBeInTheDocument();
    const address = screen.getByLabelText("Address to open");
    fireEvent.click(screen.getByRole("button", { name: "Send the request" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Write the address that you want to open, like api.example.com.");
    expect(address).toHaveAttribute("aria-invalid", "true");
    expect(apiPost).not.toHaveBeenCalled();

    fireEvent.change(address, { target: { value: "example.com" } });
    fireEvent.click(screen.getByRole("button", { name: "Send the request" }));
    await waitFor(() => expect(apiPost).toHaveBeenCalledTimes(1));
    expect(screen.queryByRole("alert")).toBeNull();
    expect(apiPost.mock.calls[0][1].workload).toMatchObject({
      type: "WORKLOAD_TYPE_BANDWIDTH",
      bandwidth: { targetUrl: "https://example.com" },
    });
  });
});
