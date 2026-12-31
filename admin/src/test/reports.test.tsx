/** The reports: every row since a day, page after page, in a file that a program for tables reads and does not run. */
import "@testing-library/jest-dom/vitest";

import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { Reports } from "@/components/network/reports";
import { csv } from "@/lib/csv";

const past = (days: number) => new Date(Date.now() - days * 86_400_000).toISOString();
const id = (n: number) => `${n}1111111-0000-4000-8000-000000000001`;
let asked: string[];
let files: { name: string; text: string }[];
let answer: (path: string, init?: RequestInit) => Response;

beforeEach(() => {
  asked = [];
  files = [];
  const blobs: Blob[] = [];
  vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
    asked.push(url.replace("/api/v1/admin", ""));
    return answer(url, init);
  }));
  URL.createObjectURL = (blob) => `blob:${blobs.push(blob as Blob) - 1}`;
  URL.revokeObjectURL = () => {};
  vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) {
    const at = files.push({ name: this.download, text: "" }) - 1;
    const reader = new FileReader();
    reader.onload = () => (files[at]!.text = String(reader.result));
    reader.readAsText(blobs[Number(this.href.replace("blob:", ""))]!);
  });
});
afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

const press = (report: string) => fireEvent.click(screen.getByRole("button", { name: `Download ${report}` }));

it("goes back page after page until the day, and no further", async () => {
  const [a, b, c, d] = [past(1), past(2), past(3), past(40)];
  const row = (n: number, began: string) => ({ id: id(n), customer: id(8), machine: id(9), region: "it-milan", began, open: false, bytes_in: 5, bytes_out: 0 });
  answer = (url) =>
    Response.json(url.includes("before=") ? { connections: [row(3, c!), row(4, d!)], more: true } : { connections: [row(1, a!), row(2, b!)], more: true });
  render(<Reports />);
  press("Connections of the VPN");
  expect(await screen.findByText("3 lines in the file.")).toBeInTheDocument();
  expect(asked).toEqual(["/network/connections", `/network/connections?before=${encodeURIComponent(b!)}`]);
  await vi.waitFor(() => expect(files[0]?.text).toContain(id(3)));
  const lines = files[0]!.text.replace("\uFEFF", "").trimEnd().split("\r\n");
  expect(lines[0]).toBe("Connection,Customer,Computer,Place,Began,Ended,Why it ended,Bytes in,Bytes out");
  expect(lines[1]).toBe(`${id(1)},81111111,91111111,"Italy, Milan",${a},,,5,0`);
  expect(lines).toHaveLength(4);
  expect(files[0]!.name).toMatch(/^iogrid-vpn-connections-\d{4}-\d\d-\d\d-to-\d{4}-\d\d-\d\d\.csv$/);
});

it("saves no half of a report when a page does not come", async () => {
  answer = (url) => (url.includes("before=") ? Response.json({ message: "away" }, { status: 503 }) : Response.json({ acts: [{ id: 9, at: past(1), by: id(4), act: "GET /network" }], more: true }));
  render(<Reports />);
  press("What administrators did");
  expect(await screen.findByText(/^There is no file/)).toBeInTheDocument();
  expect(asked[1]).toBe("/acts?before=9");
  expect(files).toEqual([]);
});

it("has every computer, also when there are more than one page of them", async () => {
  const bodies: unknown[] = [];
  answer = (_, init) => {
    const { page } = JSON.parse(String(init?.body));
    bodies.push(page.pageToken);
    return Response.json(page.pageToken ? { providers: [{ id: { value: id(2) }, displayName: "B" }] } : { providers: [{ id: { value: id(1) }, displayName: "A" }], page: { nextPageToken: "next" } });
  };
  render(<Reports />);
  press("Computers");
  expect(await screen.findByText("2 lines in the file.")).toBeInTheDocument();
  expect(bodies).toEqual(["", "next"]);
});

it("offers each report once, and takes the day that somebody picks", async () => {
  answer = () => Response.json({ orders: [], more: false });
  render(<Reports />);
  expect(screen.getAllByTestId("report").map((r) => r.querySelector("b")!.textContent)).toEqual(["Connections of the VPN", "Orders", "What administrators did", "Accounts", "Computers"]);
  fireEvent.change(screen.getByLabelText("Since"), { target: { value: "2026-12-01" } });
  press("Orders");
  expect(await screen.findByText("0 lines in the file.")).toBeInTheDocument();
  expect(files[0]!.name).toContain("orders-2026-12-01-to-");
});

it("lets no cell run as a formula, and keeps quotes and commas", () => {
  expect(csv([["=1+1", "@x", 'a "b", c', -5, undefined, null, "ü"]])).toBe("\uFEFF'=1+1,'@x,\"a \"\"b\"\", c\",-5,,,ü\r\n");
});
