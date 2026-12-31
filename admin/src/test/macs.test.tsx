/** The machines: which there are, whether each may work, and the answer that its owner waits for. */
import "@testing-library/jest-dom/vitest";

import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { toast } from "sonner";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Macs } from "@/components/macs/list";
import { OneMac } from "@/components/macs/mac";
import type { Mac } from "@/components/macs/macs";

// A press that comes at once is taken: nobody waits a second here (lib/use-settled.ts).
vi.mock("@/lib/use-settled", () => ({ useSettled: () => true }));

const id = (n: number) => `${n}1111111-0000-4000-8000-000000000001`;
const mac = (n: number, more: Partial<Mac>): Mac => ({
  id: { value: id(n) },
  ownerUserId: { value: id(9) },
  displayName: `Mac ${n}`,
  status: "PROVIDER_STATUS_ACTIVE",
  hostInfo: { cpuModel: "Apple M4", totalMemoryMib: "24576", daemonVersion: "0.1.6" },
  buildCheck: {},
  ...more,
});
const asked = (askedAt: string) => ({ buildCheck: { askedAt, termsVersion: "2026-12-26" } });

let macs: Mac[];
let put: Response;
let more: boolean;
let earned: (url: string) => Response;
const sent: { url: string; method?: string; body: unknown }[] = [];
const streams: { url: string; heard: Map<string, (e: unknown) => void> }[] = [];

beforeEach(() => {
  sent.length = 0;
  streams.length = 0;
  more = false;
  put = Response.json({ trusted: true });
  earned = () => Response.json({ summary: {} });
  vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
    if (url.endsWith("/list")) {
      expect(JSON.parse(String(init?.body))).toEqual({ page: { pageSize: 200 } });
      return Response.json({ providers: macs, page: more ? { nextPageToken: "x" } : {} });
    }
    if (url.endsWith("/build-trust")) {
      sent.push({ url, method: init?.method, body: JSON.parse(String(init?.body)) });
      return put;
    }
    if (url.endsWith("/removal")) {
      sent.push({ url, method: init?.method, body: init?.body });
      return new Response(null, { status: 204 });
    }
    if (url.endsWith("/programs")) return Response.json({ machines: [] });
    return earned(url);
  }));
  vi.stubGlobal("EventSource", class {
    heard = new Map<string, (e: unknown) => void>();
    constructor(public url: string) {
      streams.push(this);
    }
    addEventListener(name: string, f: (e: unknown) => void) {
      this.heard.set(name, f);
    }
    removeEventListener() {}
    close() {}
  });
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const button = (name: string) => screen.getByRole("button", { name });
const write = (reason: string) => fireEvent.change(screen.getByLabelText("What its owner reads"), { target: { value: reason } });

describe("all machines", () => {
  it("shows who waits, the longest first, and says of each other one what is so", async () => {
    macs = [
      mac(1, asked("2026-12-26T08:00:00Z")),
      mac(2, asked("2026-12-25T08:00:00Z")),
      mac(3, {}),
      mac(4, { ...asked("2026-12-25T08:00:00Z"), removedAt: "2026-12-26T08:00:00Z" }),
      mac(5, { buildCheck: { ...asked("2026-12-25T08:00:00Z").buildCheck, answeredAt: "2026-12-25T09:00:00Z", reason: "too old" } }),
      mac(6, { buildCheck: { checked: true } }),
    ];
    render(<Macs />);
    const wait = within(await screen.findByRole("region", { name: "Wait for a yes" }));
    await waitFor(() => expect(wait.getAllByRole("heading", { level: 3 }).map((h) => h.textContent)).toEqual(["Mac 2", "Mac 1"]));
    const rows = screen.getAllByTestId("mac");
    expect(rows.map((r) => r.textContent)).toEqual([
      expect.stringContaining("Waits for a yes."),
      expect.stringContaining("Waits for a yes."),
      expect.stringContaining("May not work with private apps."),
      expect.stringContaining("Taken out."),
      expect.stringContaining("Not yet: too old."),
      expect.stringContaining("May work."),
    ]);
  });

  it("says what each machine is, and what it brought", async () => {
    macs = [
      mac(1, {
        displayName: "Studio Mac",
        hostInfo: {
          platform: "PLATFORM_MACOS", architecture: "ARCHITECTURE_ARM64", osVersion: "macOS 26.5.1 Tahoe",
          daemonVersion: "0.1.4", totalMemoryMib: "16384", cpuModel: "Apple M1", cpuLogicalCores: 8,
        },
      }),
      mac(2, { displayName: "Old laptop", hostInfo: {} }),
    ];
    earned = (url) => (url.includes(id(1)) ? Response.json({ summary: { settledGrid: { micros: "850000" }, settledBuilds: "7" } }) : Response.json({ message: "no" }, { status: 503 }));
    render(<Macs />);
    const [first, second] = await screen.findAllByTestId("mac");
    expect(first).toHaveTextContent("macOS 26.5.1 Tahoe · arm64 · iogrid 0.1.4");
    expect(first).toHaveTextContent("Apple M1 · 8 processors · 16 GB memory");
    await waitFor(() => expect(first).toHaveTextContent("Settled on the chain: 0.85 GRID for 7 builds."));
    expect(second).toHaveTextContent("It has not said what it is.");
    // Its box is seen first, with the sign of its system on it. Of one that has not said what it is, the place stays empty.
    expect(first!.querySelector(".os")).toHaveClass("dev", "studio");
    expect(second!.querySelector(".os")).toBeEmptyDOMElement();
    await waitFor(() => expect(second).toHaveTextContent("could not be loaded"));
  });

  it("draws each as the box that it is, whatever its name is", async () => {
    const host = (platform: string, model: string) => ({ displayName: "Studio Mac", hostInfo: { platform, model } });
    macs = [
      mac(1, { ...host("PLATFORM_MACOS", "Mac16,10"), ...asked("2026-12-25T08:00:00Z") }),
      mac(2, host("PLATFORM_LINUX", "laptop")),
      mac(3, host("PLATFORM_WINDOWS", "desktop")),
      mac(4, host("PLATFORM_MACOS", "Mac99,1")),
    ];
    render(<Macs />);
    const all = await screen.findAllByTestId("mac");
    expect(all.map((row) => row.querySelector(".os")!.className)).toEqual(["os dev mini", "os dev laptop", "os dev tower", "os dev studio"]);
    expect(screen.getByRole("region", { name: "Wait for a yes" }).querySelector(".os")).toHaveClass("mini");
  });

  it("finds one by a part of its name or number, and says when not every machine is in the list", async () => {
    macs = [1, 2, 3, 4, 5, 6].map((n) => mac(n, {}));
    more = true;
    render(<Macs />);
    const field = await screen.findByLabelText("A part of the name or number");
    fireEvent.change(field, { target: { value: "mac 4" } });
    expect(screen.getAllByTestId("mac").map((r) => within(r).getByRole("link", { name: "Mac 4" }).textContent)).toEqual(["Mac 4"]);
    fireEvent.change(field, { target: { value: id(5) } });
    expect(screen.getAllByTestId("mac")).toHaveLength(1);
    fireEvent.change(field, { target: { value: "nobody" } });
    expect(screen.getByText("Nothing with this name or number among the first 200.")).toBeInTheDocument();
    expect(screen.getByText("6 machines or more")).toBeInTheDocument();
  });
});

describe("one machine", () => {
  const open = async () => {
    render(<OneMac id={id(1)} />);
    await screen.findByRole("heading", { level: 1, name: "Mac 1" });
  };

  it.each([
    [{ trusted: true, looked_at: "2026-12-26T08:00:00Z" }, "Let it work", "Let it work", "Mac 1 may work now."],
    [{ trusted: false }, "Not yet, and why", "Tell the owner", "Mac 1 may not work yet. Its owner reads why."],
  ])("sends the answer %j with its reason, and reads the list again", async (word, ask, answer, says) => {
    macs = [mac(1, asked("2026-12-26T08:00:00Z"))];
    await open();
    fireEvent.click(button(ask));
    expect(screen.getByLabelText("What its owner reads")).toHaveValue("");
    write(" ");
    const sheet = within(screen.getByRole("dialog"));
    fireEvent.click(sheet.getByRole("button", { name: answer }));
    expect(screen.getByRole("alert")).toHaveTextContent("Write a reason first.");
    expect(sent).toEqual([]);
    write("  seen by video ");
    fireEvent.click(sheet.getByRole("button", { name: answer }));
    expect(await screen.findByText(says)).toBeInTheDocument();
    expect(sent).toEqual([
      { url: `/api/v1/admin/providers/${id(1)}/build-trust`, method: "PUT", body: { ...word, reason: "seen by video" } },
    ]);
  });

  it("says yes to what the page showed, also when the Mac was set up again and asks anew", async () => {
    macs = [mac(1, asked("2026-12-26T08:00:00.123456Z"))];
    await open();
    fireEvent.click(button("Let it work"));
    write("seen by video");
    macs = [mac(1, asked("2026-12-26T09:00:00Z"))];
    put = Response.json({ code: "set_up_again", message: "the machine was set up again" }, { status: 409 });
    const says = vi.spyOn(toast, "error");
    fireEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Let it work" }));
    await waitFor(() => expect(says).toHaveBeenCalledWith("Nothing has changed: the machine was set up again"));
    expect(sent.map((s) => s.body)).toEqual([{ trusted: true, reason: "seen by video", looked_at: "2026-12-26T08:00:00.123456Z" }]);
  });

  it("takes a yes back, with a reason too", async () => {
    macs = [mac(1, { buildCheck: { checked: true } })];
    await open();
    expect(screen.queryByRole("button", { name: "Let it work" })).toBeNull();
    fireEvent.click(button("Take the yes back"));
    write("sold");
    fireEvent.click(button("Take it back"));
    await waitFor(() => expect(sent.map((s) => s.body)).toEqual([{ trusted: false, reason: "sold" }]));
  });

  it("keeps the question and the reason when the answer did not arrive", async () => {
    macs = [mac(1, asked("2026-12-26T08:00:00Z"))];
    put = Response.json({ code: "failed_precondition", message: "removed" }, { status: 409 });
    await open();
    fireEvent.click(button("Let it work"));
    write("ok");
    const answer = within(screen.getByRole("dialog")).getByRole("button", { name: "Let it work" });
    fireEvent.click(answer);
    await waitFor(() => expect(sent).toHaveLength(1));
    await waitFor(() => expect(answer).not.toHaveAttribute("aria-busy", "true"));
    expect(screen.getByLabelText("What its owner reads")).toHaveValue("ok");
  });

  const silent = () => ({ lastSeenAt: new Date(Date.now() - 25 * 3_600_000).toISOString() });
  const inSheet = (name: string) => within(screen.getByRole("dialog")).getByRole("button", { name });

  it("takes out one that nobody has heard of for a day", async () => {
    macs = [mac(1, silent())];
    await open();
    fireEvent.click(button("Take it out"));
    fireEvent.click(inSheet("Not now"));
    expect(sent).toEqual([]);
    fireEvent.click(button("Take it out"));
    fireEvent.click(inSheet("Take it out"));
    expect(await screen.findByText("Mac 1 is taken out.")).toBeInTheDocument();
    expect(sent.map((s) => [s.method, s.url])).toEqual([["POST", `/api/v1/admin/providers/${id(1)}/removal`]]);
  });

  it("does not take out one that is there, or is back since the page was opened", async () => {
    macs = [mac(1, silent())];
    await open();
    fireEvent.click(button("Take it out"));
    macs = [mac(1, { lastSeenAt: new Date().toISOString() })];
    fireEvent.click(inSheet("Take it out"));
    expect(await screen.findByText("Mac 1 is back, so it stays.")).toBeInTheDocument();
    expect(sent).toEqual([]);
    await waitFor(() => expect(screen.queryByRole("button", { name: "Take it out" })).toBeNull());
  });

  it("leads to its owner by a number, and shows live what it is given to do", async () => {
    macs = [mac(1, {})];
    await open();
    expect(screen.getByRole("link", { name: "See its owner" })).toHaveAttribute("href", `/people/person?u=${id(9)}`);
    expect(streams.map((s) => s.url)).toEqual([`/api/v1/admin/providers/${id(1)}/audit/stream`]);
  });

  it("says when no machine has the number", async () => {
    macs = [];
    render(<OneMac id={id(1)} />);
    expect(await screen.findByRole("heading", { level: 1, name: "A Mac that is not in the list" })).toBeInTheDocument();
    expect(screen.getByText(/No machine has this number/)).toBeInTheDocument();
  });
});
