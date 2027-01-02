/** Today: what waits for one of us, put together from the answers of several services. */
import "@testing-library/jest-dom/vitest";

import { act, cleanup, configure, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { toast } from "sonner";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { Mac } from "@/components/macs/macs";
import { version } from "@/components/today/now";
import { headline, Today } from "@/components/today/today";
import * as api from "@/lib/api";
import { ApiError, type ApiClient } from "@/lib/api";

// The first drawing takes seconds on a busy machine, and a look waits one of them.
configure({ asyncUtilTimeout: 10_000 });
vi.setConfig({ testTimeout: 30_000 });

// A press that comes at once is taken: nobody waits a second here (lib/use-settled.ts).
const push = vi.hoisted(() => vi.fn());
vi.mock("next/navigation", () => ({ useRouter: () => ({ push }) }));
vi.mock("@/lib/use-settled", () => ({ useSettled: () => true }));

const id = (n: number) => `${n}1111111-0000-4000-8000-000000000001`;
const mac = (n: number, more: Partial<Mac>): Mac => ({
  id: { value: id(n) },
  ownerUserId: { value: id(9) },
  displayName: `Mac ${n}`,
  hostInfo: { cpuModel: "Apple M4", totalMemoryMib: "24576", daemonVersion: "0.1.6" },
  buildCheck: {},
  lastSeenAt: new Date().toISOString(),
  ...more,
});
const asked = (askedAt: string) => ({ buildCheck: { askedAt, termsVersion: "2026-12-26" } });
const hours = (n: number) => new Date(Date.now() - n * 3_600_000).toISOString();

type Answers = Record<string, unknown>;
const QUIET: Answers = {
  "/api/v1/admin/alarms": { alarms: [] },
  "/api/v1/admin/credit/receipts": { receipts: [], all: 0, next: "" },
  "/api/v1/admin/credit/money": { money: [], all: 0 },
  "/api/v1/admin/wishes": { wishes: [], all: 0 },
  "/api/v1/admin/credit": { accounts: [], open_holds: [] },
  "/api/v1/admin/programs": { machines: [] },
  "/api/v1/admin/requests": { requests: [] },
  "/api/v1/admin/misuse?open=yes": { reports: [] },
};
let answers: Answers;
let macs: Mac[];
let more: boolean;
const get = vi.fn();
const post = vi.fn();
const put = vi.fn();
const lists = () => post.mock.calls.filter(([path]) => path === "/api/v1/admin/providers/list").length;

beforeEach(() => {
  [answers, macs, more] = [{ ...QUIET }, [], false];
  get.mockImplementation(async (path: string) => {
    if (answers[path] instanceof Error) throw answers[path];
    return answers[path];
  });
  post.mockImplementation(async (path: string, body: unknown) => {
    if (path !== "/api/v1/admin/providers/list") return undefined;
    expect(body).toEqual({ page: { pageSize: 200 } });
    return { providers: macs, page: more ? { nextPageToken: "x" } : {} };
  });
  put.mockResolvedValue({ trusted: true });
  vi.spyOn(api, "browserApi").mockReturnValue({ get, post, put } as unknown as ApiClient);
  for (const kind of ["error", "info"] as const) vi.spyOn(toast, kind);
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.restoreAllMocks();
  for (const f of [get, post, put]) f.mockReset();
});

const title = (text: string) => screen.findByRole("heading", { level: 1, name: text });
const button = (name: string) => screen.getByRole("button", { name });

it("does not lose somebody who is invited and asks for the app on the iPhone", async () => {
  const wish = { mail: "a@example.org", what: "invitation", asked_at: hours(2), invited: true, account: true };
  answers["/api/v1/admin/wishes"] = { wishes: [{ ...wish, wants: "vpn" }, { ...wish, mail: "b@example.org", wants: "phone" }], all: 2 };
  render(<Today />);
  await title("One thing needs you.");
  expect(screen.getByText("Ask for the app on the iPhone").closest("li")).toHaveTextContent("One person, invited already.");
  expect(screen.getByRole("link", { name: "Open who asks for the app on the iPhone" })).toHaveAttribute("href", "/people/asked");
  expect(screen.queryByRole("link", { name: /to come in/ })).toBeNull();
});

describe("the headline", () => {
  it("counts, and says nothing that nobody knows", () => {
    expect(headline([0, 0], false)).toBe("Nothing needs you.");
    expect(headline([1, 0], false)).toBe("One thing needs you.");
    expect(headline([1, 3, null], true)).toBe("Four things need you.");
    expect(headline([17], false)).toBe("17 things need you.");
    expect(headline([0, null], false)).toBe("Today");
    expect(headline([0, null], true)).toBe("Not everything could be looked at.");
  });

  it("says that nothing needs anybody only when every service has said so", async () => {
    render(<Today />);
    await title("Nothing needs you.");
    expect(screen.getByText("Looked at just now.")).toBeInTheDocument();
    expect(screen.getByText("No alarm, and no money that waits.")).toBeInTheDocument();
    cleanup();
    answers["/api/v1/admin/credit/receipts"] = new Error("billing-svc does not answer");
    render(<Today />);
    await title("Not everything could be looked at.");
    expect(screen.getByRole("alert")).toHaveTextContent("so some may wait: billing-svc does not answer");
    expect(screen.queryByText("No alarm, and no money that waits.")).toBeNull();
  });

  it("counts alarms, money, Macs and, as one thing, all who ask", async () => {
    answers["/api/v1/admin/alarms"] = { alarms: [{ id: 1, text: "It is late.", created_at: hours(1) }] };
    answers["/api/v1/admin/wishes"] = {
      wishes: ["a", "b"].map((name) => ({ mail: `${name}@example.org`, what: "invitation", wants: "phone", asked_at: hours(2), invited: false })),
      all: 2,
    };
    macs = [mac(1, asked(hours(2)))];
    render(<Today />);
    await title("Three things need you.");
    expect(screen.getByRole("link", { name: "Two people ask to come in" })).toHaveAttribute("href", "#ask");
  });

  it("counts the reports of misuse without a decision, and says how old the first one is", async () => {
    const day = (n: number) => new Date(Date.now() - n * 86_400_000).toISOString().slice(0, 10);
    answers["/api/v1/admin/misuse?open=yes"] = { reports: [3, 1].map((n) => ({ id: id(n), arrived_on: day(n), happened_at: hours(90), noted_at: hours(1), did: [] })) };
    render(<Today />);
    await title("Two things need you.");
    expect(screen.getByText("2 reports are open, the first came 3 days ago.")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Open the reports of misuse" })).toHaveAttribute("href", "/network/misuse");
  });

  it("counts who waits for an answer about their data, and not a deletion that goes by itself", async () => {
    const one = { id: id(1), user: id(2), mail: "a@example.org", wants: "see", state: "open", arrived_on: "2098-12-20", due_on: "2099-01-20", held: "", files: 0 };
    answers["/api/v1/admin/requests"] = { requests: [{ ...one, id: id(3), wants: "erase", state: "set" }] };
    render(<Today />);
    await title("Nothing needs you.");
    cleanup();
    answers["/api/v1/admin/requests"] = { requests: [one] };
    render(<Today />);
    await title("One thing needs you.");
    expect(screen.getByText("1 person waits for an answer, the first until 20 Jan 2099.")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Open the requests about personal data" })).toHaveAttribute("href", "/people/requests");
  });

  it("looks again every half a minute, and not while nobody sees the page", async () => {
    vi.useFakeTimers();
    render(<Today />);
    await act(() => vi.advanceTimersByTimeAsync(100));
    answers["/api/v1/admin/alarms"] = { alarms: [{ id: 1, text: "It is late.", created_at: hours(1) }] };
    await act(() => vi.advanceTimersByTimeAsync(20_000));
    expect(screen.getByText("Looked at 20 seconds ago.")).toBeInTheDocument();
    await act(() => vi.advanceTimersByTimeAsync(10_000));
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("One thing needs you.");

    const hidden = vi.spyOn(document, "hidden", "get").mockReturnValue(true);
    const before = get.mock.calls.length;
    await act(() => vi.advanceTimersByTimeAsync(300_000));
    expect(get.mock.calls.length).toBe(before);
    hidden.mockReturnValue(false);
    await act(async () => void document.dispatchEvent(new Event("visibilitychange")));
    expect(get.mock.calls.length).toBeGreaterThan(before);
  });
});

describe("who asks to come in", () => {
  it("is invited with one press, and stays as one line that says what is so", async () => {
    const wish = { mail: "a@example.org", what: "invitation", wants: "phone", asked_at: hours(2), invited: false };
    answers["/api/v1/admin/wishes"] = { wishes: [wish], all: 1 };
    render(<Today />);
    await title("One thing needs you.");
    expect(screen.getByText("Wants a phone. Asked 2 hours ago.")).toBeInTheDocument();
    answers["/api/v1/admin/wishes"] = { wishes: [{ ...wish, invited: true }], all: 1 };
    fireEvent.click(button("Invite a@example.org"));
    await title("Nothing needs you.");
    expect(post).toHaveBeenCalledWith("/api/v1/admin/wishes/invite", { mail: "a@example.org" });
    expect(screen.getByRole("status")).toHaveTextContent("a@example.org Can sign in now. No mail has left. Write to them");
    expect(screen.queryByRole("button", { name: /^Invite/ })).toBeNull();
  });
});

describe("a new Mac", () => {
  const write = (reason: string) => fireEvent.change(screen.getByLabelText("What its owner reads"), { target: { value: reason } });

  it("shows who waits, the longest first, with what we know of it", async () => {
    macs = [
      mac(1, asked(hours(2))),
      mac(2, { ...asked(hours(30)), lastSeenAt: hours(3), hostInfo: { cpuModel: "Apple M1", totalMemoryMib: "8192", daemonVersion: "0.1.5" } }),
      mac(3, { buildCheck: { checked: true } }),
      mac(4, { ...asked(hours(40)), removedAt: hours(1) }),
      mac(5, { buildCheck: { ...asked(hours(40)).buildCheck, answeredAt: hours(1), reason: "too old" } }),
    ];
    answers["/api/v1/admin/programs"] = { machines: [{ provider_id: id(2), version: "0.1.5", state: "offered", wanted: { version: "0.1.6" } }] };
    render(<Today />);
    const cards = await screen.findAllByTestId("new-mac");
    expect(cards.map((c) => within(c).getByRole("heading").textContent)).toEqual(["Mac 2", "Mac 1"]);
    expect(cards[0]).toHaveTextContent("Apple M1 · 8 GB memory");
    expect(cards[0]).toHaveTextContent("0.1.5, it should have 0.1.6");
    expect(cards[0]).toHaveTextContent("Last heard3 hours ago");
    expect(within(cards[0]!).getByText(/^We promised an answer until/).tagName).toBe("B"); // it is over
    expect(cards[1]).toHaveTextContent("Last heardjust now");
    expect(cards[1]).toHaveTextContent("Its ownerhas 3 other Macs here, 1 of them may work");
    expect(cards[1]).toHaveTextContent("accepted the terms of2026-12-26");
    expect(cards[1]).toHaveTextContent(`Number of its owner${id(9)}`);
  });

  it("says when not every machine is in the list", async () => {
    [macs, more] = [[mac(1, {})], true];
    render(<Today />);
    expect(await screen.findByRole("alert")).toHaveTextContent("more machines than these 200");
  });

  it("gets a yes only after a question that says what it means", async () => {
    const at = hours(2);
    macs = [mac(1, asked(at))];
    render(<Today />);
    await screen.findByTestId("new-mac");
    fireEvent.click(button("Let it work : Mac 1"));
    const sheet = within(screen.getByRole("dialog", { name: "Let it work?" }));
    expect(sheet.getAllByRole("listitem")).toHaveLength(3);
    expect(sheet.getByText(/its owner could read them/)).toBeInTheDocument();
    write("  seen by video ");
    put.mockImplementation(async () => {
      macs = [mac(1, { buildCheck: { checked: true } })];
    });
    fireEvent.click(sheet.getByRole("button", { name: "Let it work" }));
    await title("Nothing needs you.");
    expect(put.mock.calls).toEqual([[`/api/v1/admin/providers/${id(1)}/build-trust`, { trusted: true, reason: "seen by video", looked_at: at }]]);
    expect(screen.getByRole("status")).toHaveTextContent("Mac 1 may work now.");
  });

  it("gets a no only with its reason, and keeps the question when the answer did not arrive", async () => {
    macs = [mac(1, asked(hours(2)))];
    render(<Today />);
    await screen.findByTestId("new-mac");
    fireEvent.click(button("Not yet, and why : Mac 1"));
    fireEvent.click(button("Tell the owner"));
    expect(screen.getByRole("alert")).toHaveTextContent("Write a reason first.");
    expect(put).not.toHaveBeenCalled();
    write("Its ioGrid is too old");
    put.mockRejectedValueOnce(new ApiError(503, "unavailable", "no answer"));
    fireEvent.click(button("Tell the owner"));
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith("Nothing has changed: no answer"));
    expect(screen.getByLabelText("What its owner reads")).toHaveValue("Its ioGrid is too old");
    await waitFor(() => expect(button("Tell the owner")).not.toHaveAttribute("aria-busy"));
    fireEvent.click(button("Tell the owner"));
    await waitFor(() => expect(put).toHaveBeenCalledTimes(2));
    expect(put.mock.calls[1]![1]).toEqual({ trusted: false, reason: "Its ioGrid is too old" });
  });

  it("was answered by somebody else meanwhile: that answer stands", async () => {
    macs = [mac(1, asked(hours(2)))];
    render(<Today />);
    await screen.findByTestId("new-mac");
    fireEvent.click(button("Not yet, and why : Mac 1"));
    write("too old");
    macs = [mac(1, { buildCheck: { checked: true } })];
    fireEvent.click(button("Tell the owner"));
    expect(await screen.findByText("Mac 1 may work: somebody has said yes already.")).toBeInTheDocument();
    expect(put).not.toHaveBeenCalled();
    expect(toast.error).not.toHaveBeenCalled();
    expect(lists()).toBeGreaterThan(1);
  });
});

describe("the version", () => {
  const program = (version: string) => ({ version }) as never;
  const order = (version: string) => ({ version, way: "offer", share: 10 }) as never;
  it("is the newest that is ordered, and without an order the newest that a machine has", () => {
    expect(version({ machines: [program("0.1.9")], versions: { "0.1.9": 1, "0.1.10": 1, "": 1 } }).newest).toBe("0.1.10");
    expect(version({ machines: [], orders: [order("0.1.9"), order("0.1.10")], versions: { "0.1.8": 1 } })).toMatchObject({
      newest: "0.1.10", orders: [{ version: "0.1.10" }],
    });
  });

  it("says how many have it", async () => {
    answers["/api/v1/admin/programs"] = {
      machines: [
        { provider_id: id(1), version: "0.1.7", state: "current" }, { provider_id: id(2), version: "0.1.6", state: "failed" },
        { provider_id: id(3), version: "0.1.8", state: "current" }, { provider_id: id(4), version: "", state: "old", silent: true },
      ],
      orders: [{ version: "0.1.7", way: "self", share: 20, machines: [id(4)] }], versions: { "0.1.7": 1, "0.1.6": 1, "0.1.8": 1, "": 1 },
    };
    render(<Today />);
    const block = (await screen.findByRole("heading", { name: "Version 0.1.7" })).closest("section")!;
    expect(block).toHaveTextContent("2 of 4 machines have it. 1 did not take it.");
    expect(within(block).getByRole("progressbar")).toHaveAttribute("aria-valuenow", "50");
    expect(block).toHaveTextContent("Ordered for 20 % of the Macs and 1 machine by name. By itself, when nobody uses it.");
    expect(within(block).getByRole("link", { name: "Give out a version" })).toHaveAttribute("href", "/versions");
    expect(screen.getByText("3 of 4 machines")).toBeInTheDocument();
  });
});
