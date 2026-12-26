import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { WorkloadsPanel } from "@/app/customer/workloads/panel";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

it("offers and sends the residential proxy only: nothing else can be ordered", async () => {
  localStorage.setItem("iogrid_workspace_id", "ws-1");
  const fetch = vi.fn(async (_url: string, _init?: RequestInit) =>
    Response.json({ workspace_id: "ws-1", workloads: [], workloadId: { value: "w-1" } }),
  );
  vi.stubGlobal("fetch", fetch);
  const { container } = render(<WorkloadsPanel />);

  const submit = await screen.findByRole("button", { name: "Send the request" });
  const form = container.querySelector("form")!;
  expect(form.textContent).not.toMatch(/docker|container|gpu|ios/i);
  expect(form.querySelectorAll("select")).toHaveLength(0);

  fireEvent.change(form.querySelectorAll("input")[1], { target: { value: "example.com" } });
  fireEvent.click(submit);
  const sent = () =>
    fetch.mock.calls.find(([url, init]) => url.endsWith("/customer/workloads") && init?.body);
  await waitFor(() => expect(sent()).toBeDefined());
  expect(JSON.parse(String(sent()![1]!.body)).workload).toMatchObject({
    type: "WORKLOAD_TYPE_BANDWIDTH",
    bandwidth: { targetUrl: "https://example.com" },
  });
});
