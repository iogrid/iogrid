/** An owner asks for the check of his Mac, and an administrator answers him. */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";

import { ProviderList } from "@/app/providers/provider-list";
import type { Provider } from "@/app/providers/build-check";

const id = (n: number) => `${n}1111111-0000-4000-8000-000000000001`;
const mac = (n: number, more: Partial<Provider>): Provider => ({
  id: { value: id(n) },
  ownerUserId: { value: id(9) },
  displayName: `Mac ${n}`,
  status: "PROVIDER_STATUS_ACTIVE",
  hostInfo: { cpuModel: "Apple M4", totalMemoryMib: "24576", daemonVersion: "0.1.6" },
  buildCheck: {},
  ...more,
});
const asked = (askedAt: string) => ({ buildCheck: { askedAt, termsVersion: "2026-12-26" } });

let providers: Provider[];
let put: Response;
const sent: { url: string; method?: string; body: unknown }[] = [];
let lists = 0;
let more = false;

beforeEach(() => {
  sent.length = 0;
  lists = 0;
  more = false;
  put = Response.json({ trusted: true });
  vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
    if (url.endsWith("/list")) {
      lists++;
      expect(JSON.parse(String(init?.body))).toEqual({ page: { pageSize: 200 } });
      return Response.json({ providers, page: more ? { nextPageToken: "x" } : {} });
    }
    if (url.endsWith("/build-trust")) {
      sent.push({ url, method: init?.method, body: JSON.parse(String(init?.body)) });
      return put;
    }
    return Response.json({ summary: {} });
  }));
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const button = (name: string) => screen.getByRole("button", { name });
const write = (reason: string) =>
  fireEvent.change(screen.getByLabelText("Reason, which its owner reads"), { target: { value: reason } });

describe("the check of a Mac", () => {
  it("shows who waits, the longest first, with what an answer needs", async () => {
    providers = [
      mac(1, asked("2026-12-26T08:00:00Z")),
      mac(2, asked("2026-12-25T08:00:00Z")),
      mac(3, {}),
      mac(4, { ...asked("2026-12-25T08:00:00Z"), removedAt: "2026-12-26T08:00:00Z" }),
      mac(5, { buildCheck: { ...asked("2026-12-25T08:00:00Z").buildCheck, answeredAt: "2026-12-25T09:00:00Z", reason: "too old" } }),
    ];
    render(<ProviderList />);
    const open = await screen.findAllByTestId("open-check");
    expect(open.map((o) => o.querySelector("p")!.textContent)).toEqual(["Mac 2", "Mac 1"]);
    expect(open[0]).toHaveTextContent("Apple M4 · 24 GB memory");
    expect(open[0]).toHaveTextContent("iogrid 0.1.6");
    expect(open[0]).toHaveTextContent("accepted the terms for owners of 2026-12-26");
    expect(open[0]).toHaveTextContent(`Owner ${id(9)}, machine ${id(2)}`);
    const rows = screen.getAllByRole("row").slice(1);
    expect(rows[2]).toHaveTextContent("Not checked");
    expect(rows[3]).toHaveTextContent(/removed by its owner .*2026/);
    expect(rows[4]).toHaveTextContent("No: too old");
  });

  it.each([
    [true, "Yes, Mac 1 is checked"],
    [false, "No to Mac 1"],
  ])("sends the answer %s with its reason, and reads the list again", async (trusted, name) => {
    providers = [mac(1, asked("2026-12-26T08:00:00Z"))];
    render(<ProviderList />);
    await screen.findByTestId("open-check");
    fireEvent.click(button(name));
    expect(screen.getByRole("alert")).toHaveTextContent("Write a reason first.");
    expect(sent).toEqual([]);
    write("  seen by video ");
    providers = [mac(1, { buildCheck: { checked: trusted } })];
    fireEvent.click(button(name));
    expect(await screen.findByText("Nobody waits for the check of a Mac.")).toBeInTheDocument();
    expect(sent).toEqual([
      { url: `/api/v1/admin/providers/${id(1)}/build-trust`, method: "PUT", body: { trusted, reason: "seen by video" } },
    ]);
    expect(lists).toBe(2);
  });

  it("takes a yes back, with a reason too", async () => {
    providers = [mac(1, { buildCheck: { checked: true } })];
    render(<ProviderList />);
    const row = (await screen.findAllByRole("row"))[1];
    fireEvent.click(within(row).getByText("Checked"));
    expect(screen.queryByRole("button", { name: /^Yes/ })).toBeNull();
    write("sold");
    fireEvent.click(button("Take the check of Mac 1 back"));
    await waitFor(() => expect(sent.map((s) => s.body)).toEqual([{ trusted: false, reason: "sold" }]));
  });

  it("says when not every machine is in the list", async () => {
    providers = [mac(1, {})];
    more = true;
    render(<ProviderList />);
    expect(await screen.findByRole("alert")).toHaveTextContent("more machines than these 200");
  });

  it("keeps the question when the answer did not arrive", async () => {
    providers = [mac(1, asked("2026-12-26T08:00:00Z"))];
    put = Response.json({ code: "failed_precondition", message: "removed" }, { status: 409 });
    render(<ProviderList />);
    await screen.findByTestId("open-check");
    write("ok");
    fireEvent.click(button("Yes, Mac 1 is checked"));
    await waitFor(() => expect(button("Yes, Mac 1 is checked")).toBeEnabled());
    expect(lists).toBe(1);
    expect(screen.getByLabelText("Reason, which its owner reads")).toHaveValue("ok");
  });
});
