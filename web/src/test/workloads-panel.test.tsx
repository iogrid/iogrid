/**
 * /customer/workloads: an iOS build enters only through build-gateway (#868), so
 * the form does not offer it, and says where to send it. Old builds are still listed.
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

describe("WorkloadsPanel", () => {
  beforeEach(() => {
    apiGet.mockReset().mockResolvedValue({
      workloads: [{ id: "w1", type: "WORKLOAD_TYPE_IOS_BUILD", status: "SUCCEEDED" }],
    });
    apiPost.mockReset().mockResolvedValue({ workloadId: { value: "w2" } });
    localStorage.setItem("iogrid_workspace_id", "ws1");
  });

  it("does not offer iOS builds and says how to submit one", async () => {
    render(<WorkloadsPanel />);
    const options = within(screen.getByLabelText("Type")).getAllByRole("option");
    expect(options.map((o) => o.getAttribute("value"))).toEqual([
      "WORKLOAD_TYPE_BANDWIDTH",
      "WORKLOAD_TYPE_DOCKER",
      "WORKLOAD_TYPE_GPU",
    ]);
    const hint = screen.getByText("https://build.iogrid.org/v1/builds").closest("p")!;
    expect(hint).toHaveTextContent("does not take the API keys made here yet");
    expect(within(hint).getByRole("link")).toHaveAttribute("href", "/ios-build#get-started");
    await screen.findByText("SUCCEEDED");
  });

  it("still lists and filters the iOS builds of before", async () => {
    render(<WorkloadsPanel />);
    fireEvent.change(screen.getByLabelText("Filter by type"), {
      target: { value: "WORKLOAD_TYPE_IOS_BUILD" },
    });
    const row = (await screen.findByText("SUCCEEDED")).closest("li")!;
    expect(within(row).getByText("iOS build")).toBeInTheDocument();
  });

  it("submits the other types as before", async () => {
    render(<WorkloadsPanel />);
    fireEvent.change(screen.getByLabelText("Type"), { target: { value: "WORKLOAD_TYPE_GPU" } });
    fireEvent.change(screen.getByLabelText("Destination"), { target: { value: "registry/image" } });
    fireEvent.click(screen.getByRole("button", { name: "Submit workload" }));
    await waitFor(() =>
      expect(apiPost).toHaveBeenCalledWith("/api/v1/customer/workloads", {
        workload: {
          type: "WORKLOAD_TYPE_GPU",
          workspaceId: { value: "ws1" },
          gpu: { image: "registry/image" },
        },
      }),
    );
  });
});
