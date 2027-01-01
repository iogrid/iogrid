/** The reports: every row of the chosen days, page after page, in a file that a program for tables reads and does not run. */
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
  // At noon: the days of the page are those of the moment in which it opens, and no test may depend on the hour it runs at.
  vi.useFakeTimers({ toFake: ["Date"], now: new Date("2026-12-31T12:00:00Z") });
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
  vi.useRealTimers();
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

it("reads the days that stand there, also when midnight has passed since the page was opened", async () => {
  vi.setSystemTime(new Date("2026-12-31T23:59:59.900Z"));
  const today = new Date().toISOString();
  render(<Reports />);
  vi.setSystemTime(new Date("2027-01-01T00:00:00.100Z"));
  answer = () => Response.json({ connections: [{ id: id(1), customer: id(8), machine: id(9), region: "it-milan", began: today, open: true, bytes_in: 5, bytes_out: 0 }], more: false });
  press("Connections of the VPN");
  expect(await screen.findByText("1 line in the file.")).toBeInTheDocument();
  expect(asked).toEqual([`/network/connections?before=${encodeURIComponent("2027-01-01T00:00:00.000Z")}`]);
  expect(files[0]!.name).toBe("iogrid-vpn-connections-2026-12-01-to-2026-12-31.csv");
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

it("begins at the end of the last day that somebody picks, and leaves out what is no part of the days", async () => {
  const order = (n: number, ordered: string) => ({ id: id(n), customer: id(8), kind: "ios_build", status: "succeeded", computers: 1, ordered });
  answer = () => Response.json({ orders: [order(1, "2026-03-05T23:59:59.5Z"), order(2, "2026-03-04T00:00:00Z"), order(3, "2026-03-03T23:59:59Z")], more: true });
  render(<Reports />);
  fireEvent.change(screen.getByLabelText("Since"), { target: { value: "2026-03-04" } });
  fireEvent.change(screen.getByLabelText("Until, this day too"), { target: { value: "2026-03-05" } });
  press("Orders");
  expect(await screen.findByText("2 lines in the file.")).toBeInTheDocument();
  expect(asked).toEqual([`/work/orders?before=${encodeURIComponent("2026-03-06T00:00:00.000Z")}`]);
  expect(files[0]!.name).toBe("iogrid-orders-2026-03-04-to-2026-03-05.csv");
});

it("makes no file of days that are not there", () => {
  render(<Reports />);
  fireEvent.change(screen.getByLabelText("Since"), { target: { value: "2026-03-04" } });
  fireEvent.change(screen.getByLabelText("Until, this day too"), { target: { value: "2026-03-03" } });
  expect(screen.getByText("Choose two days, the first one not after the last one.")).toBeInTheDocument();
  for (const b of screen.getAllByRole("button", { name: /^Download/ })) expect(b).toBeDisabled();
});

it("sums up what each customer used on each day, and leaves empty what nobody measured", async () => {
  const at = (hour: string) => `2026-03-04T${hour}:00Z`;
  const vpn = (n: number, customer: string | undefined, sizes: object) => ({ id: id(n), customer, machine: id(9), region: "it-milan", began: at(`0${n}:00`), open: false, ...sizes });
  const build = (n: number, status: string, times: object) => ({ id: id(n), customer: id(7), kind: "ios_build", status, computers: 1, ordered: at(`0${n}:00`), ...times });
  answer = (url) =>
    Response.json(
      url.includes("/connections")
        ? { connections: [vpn(4, id(8), { bytes_in: 5, bytes_out: 1 }), vpn(3, id(8), {}), vpn(2, id(8), { bytes_in: 2, bytes_out: 0 }), vpn(1, undefined, {})], more: false }
        : { orders: [build(3, "failed", { began: at("03:00"), ended: at("03:06") }), build(2, "succeeded", { began: at("02:00"), ended: at("02:03") }), build(1, "cancelled", {})], more: false },
    );
  render(<Reports />);
  fireEvent.change(screen.getByLabelText("Since"), { target: { value: "2026-03-04" } });
  press("Usage");
  expect(await screen.findByText("3 lines in the file.")).toBeInTheDocument();
  await vi.waitFor(() => expect(files[0]?.text).toContain("VPN"));
  expect(files[0]!.text.replace("\uFEFF", "").trimEnd().split("\r\n").slice(1)).toEqual([
    "2026-03-04,iPhone build,71111111,3,1,,,9",
    "2026-03-04,VPN,,1,,,,",
    "2026-03-04,VPN,81111111,3,,7,1,",
  ]);
});

it("says of each act on whom it was, and how it stood before and after", async () => {
  answer = () =>
    Response.json({ acts: [{ id: 9, at: past(1), by: id(4), who: "root@example.org", act: `PUT /providers/${id(9)}/stop`, said: { stopped: true, why: "Too hot" }, status: 200, before: { held: false }, after: { held: true } }], more: false });
  render(<Reports />);
  press("What administrators did");
  expect(await screen.findByText("1 line in the file.")).toBeInTheDocument();
  await vi.waitFor(() => expect(files[0]?.text).toContain("Too hot"));
  const [heads, line] = files[0]!.text.replace("\uFEFF", "").split("\r\n");
  expect(heads).toBe("Line,When,Who,What,On whom,With,Before and after,The call,Answer");
  expect(line).toContain('"Stopped a computer, or let it work again",Computer 91111111,"{""stopped"":true,""why"":""Too hot""}","stopped: no, then yes",');
});

it("offers each report once, and takes the day that somebody picks", async () => {
  answer = () => Response.json({ orders: [], more: false });
  render(<Reports />);
  expect(screen.getAllByTestId("report").map((r) => r.querySelector("b")!.textContent)).toEqual(["Connections of the VPN", "Usage", "Orders", "Reports of misuse", "What administrators did", "Accounts", "Computers"]);
  fireEvent.change(screen.getByLabelText("Since"), { target: { value: "2026-12-01" } });
  press("Orders");
  expect(await screen.findByText("0 lines in the file.")).toBeInTheDocument();
  expect(files[0]!.name).toContain("orders-2026-12-01-to-");
});

it("lets no cell run as a formula, and keeps quotes and commas", () => {
  expect(csv([["=1+1", "@x", 'a "b", c', -5, undefined, null, "ü"]])).toBe("\uFEFF'=1+1,'@x,\"a \"\"b\"\", c\",-5,,,ü\r\n");
});

it("has the reports of misuse, and nobody in them", async () => {
  const report = { id: id(1), arrived_on: "2026-12-30", happened_at: past(3), noted_at: past(2), ended_at: past(1), ended_how: "answered", did: ["computer", "answered"], mail: "teller@example.org", address: "203.0.113.9" };
  answer = () => Response.json({ reports: [report], more: false });
  render(<Reports />);
  press("Reports of misuse");
  expect(await screen.findByText("1 line in the file.")).toBeInTheDocument();
  await vi.waitFor(() => expect(files[0]?.text).toContain("stopped a computer"));
  expect(files[0]!.text).not.toMatch(/teller|203\.0/);
  expect(asked).toEqual(["/misuse"]);
});
