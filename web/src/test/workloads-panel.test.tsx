/**
 * /builds/addresses, for the day when it opens: an iOS build enters only through build-gateway (#868), so
 * the form cannot send one. Old builds are still listed. Until then its page leads to what is said of it.
 */
import { describe, expect, it, vi, beforeEach } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";

import AddressesPage from "@/app/(mine)/builds/addresses/page";
import { WorkloadsPanel } from "@/app/customer/workloads/panel";
import { ADDRESSES_OPEN, PRODUCTS } from "@/content/products";

vi.mock("@/lib/signed-in", () => ({ signedIn: async () => ({ id: "u1" }) }));
vi.mock("next/navigation", () => ({
  redirect: (to: string) => {
    throw new Error(`goes to ${to}`);
  },
}));
vi.mock("sonner", () => ({
  toast: { success: vi.fn(), error: vi.fn() },
}));

const apiGet = vi.fn();
const apiPost = vi.fn();
vi.mock("@/lib/api", () => ({
  browserApi: () => ({ get: apiGet, post: apiPost }),
}));

vi.mock("@/lib/use-workspace", () => ({ useWorkspace: () => ({ id: "ws1" }) }));

it("is not shown while it is not open: its address leads to the page that says so", async () => {
  expect(ADDRESSES_OPEN).toBe("price" in PRODUCTS.proxy);
  await expect(AddressesPage()).rejects.toThrow("goes to /soon/home");
});

describe("WorkloadsPanel", () => {
  beforeEach(() => {
    apiGet.mockReset().mockResolvedValue({
      workloads: [{ id: "w1", type: "WORKLOAD_TYPE_IOS_BUILD", status: "succeeded" }],
    });
    apiPost.mockReset().mockResolvedValue({ workloadId: { value: "w2" } });
  });

  it("still lists and filters the iOS builds of before", async () => {
    render(<WorkloadsPanel />);
    fireEvent.change(screen.getByLabelText("Show only"), {
      target: { value: "WORKLOAD_TYPE_IOS_BUILD" },
    });
    const row = (await screen.findByText("Done")).closest("li")!;
    expect(within(row).getByText("An app for iPhone")).toBeInTheDocument();
  });

  it("has words for people, and none of our services", async () => {
    const { container } = render(<WorkloadsPanel />);
    await screen.findByText("Done");
    expect(container.textContent).not.toMatch(/_|docker|container|bandwidth|residential|GPU|category/i);
    const use = screen.getByLabelText("What is it for?");
    expect(use).toHaveDisplayValue("To compare prices");
    fireEvent.change(use, { target: { value: "qa_uptime" } });
    fireEvent.change(screen.getByLabelText("Address to open"), { target: { value: "example.com" } });
    fireEvent.click(screen.getByRole("button", { name: "Send the request" }));
    await waitFor(() => expect(apiPost).toHaveBeenCalledTimes(1));
    expect(apiPost.mock.calls[0]![1].workload.bandwidth.category).toBe("qa_uptime");
  });

  it("sends nothing but a request through a home", async () => {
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
