/** The page of one phone for its owner, with a made-up service. From the start on it is the page of a demo (demo-page.test.tsx). */
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { OwnPhone } from "@/app/phone/[id]/own-phone";
import type { ToServer } from "@/lib/demo/protocol";
import { clock, when, type Phone } from "@/lib/phones";

const ID = "a".repeat(32);
const WORKSPACE = "18c9fd5d-0000-4000-8000-000000000001";
const PLACE = `/api/v1/customer/phones/${ID}`;
const demo = { state: "starting", app: "Shop", platform: "android", waited_seconds: 1 };

class Socket {
  static all: Socket[] = [];
  static readonly OPEN = 1;
  readyState = 1;
  bufferedAmount = 0;
  sent: ToServer[] = [];
  onopen?: () => void;
  onmessage?: (e: { data: string | ArrayBuffer }) => void;
  onclose?: (e: { code: number }) => void;
  constructor(readonly url: string) {
    Socket.all.push(this);
  }
  send(m: string) {
    this.sent.push(JSON.parse(m) as ToServer);
  }
  close() {}
}

let state: Phone["state"];
let more: Partial<Phone>;
let refused: Record<string, [number, string]>;
const fetched = vi.fn(async (url: string, init: RequestInit = {}) => {
  const { pathname, searchParams } = new URL(url, "http://localhost");
  expect(searchParams.get("workspace_id")).toBe(WORKSPACE);
  const call = `${init.method ?? "GET"} ${pathname.replace(PLACE, "") || "/"}`;
  const no = refused[call];
  if (no) return Response.json({ error: no[1] }, { status: no[0] });
  if (call === "POST /open") return Response.json({ id: "d1", viewer_key: "k".repeat(43), ...demo }, { status: state === "running" ? 200 : 201 });
  return Response.json({ id: ID, name: "For Ada", app: "Shop", platform: "android", stays: true, state, ...more });
});
/** What the page has said when it opened the phone. */
const chosen = () => fetched.mock.calls.filter(([url, init]) => init?.method === "POST" && url.includes("/open")).map(([, init]) => (init!.body ? (JSON.parse(String(init!.body)) as object) : undefined));
const later = (ms: number) => act(async () => void (await vi.advanceTimersByTimeAsync(ms)));
const opened = () => fetched.mock.calls.filter(([, init]) => init?.method === "POST").length;

const say = (m: object) => act(async () => Socket.all.at(-1)!.onmessage!({ data: JSON.stringify(m) }));
const show = async () => {
  render(<OwnPhone buildUrl="https://build.example" id={ID} workspace={WORKSPACE} />);
  await act(async () => {});
};
const press = async (name: string) => {
  await act(async () => {
    const button = screen.getByRole("button", { name });
    button.focus();
    fireEvent.click(button);
  });
};
/** He has pressed "Open" on the page with all phones. */
const begins = () => sessionStorage.setItem("iogrid-phone-begins", ID);
const picture = async () => {
  await say({ t: "demo", ...demo, state: "running" });
  await say({ t: "hello", width: 200, height: 400, codec: "jpeg", device: "Android phone", platform: "android" });
  const data = Uint8Array.from({ length: 20 }, (_, i) => (i === 0 ? 2 : i === 1 ? 1 : 0)).buffer;
  await act(async () => Socket.all.at(-1)!.onmessage!({ data }));
};
const closed = vi.fn();

beforeEach(() => {
  sessionStorage.clear();
  localStorage.clear();
  window.name = "";
  state = "paused";
  more = {};
  refused = {};
  Socket.all = [];
  fetched.mockClear();
  closed.mockClear();
  vi.stubGlobal("fetch", fetched);
  vi.stubGlobal("WebSocket", Socket);
  vi.stubGlobal("close", closed);
  vi.stubGlobal("matchMedia", () => ({ matches: false }));
  vi.stubGlobal("createImageBitmap", async () => ({ close() {} }));
  vi.stubGlobal("resizeTo", vi.fn());
  vi.stubGlobal("moveTo", vi.fn());
  vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockReturnValue(null);
  vi.spyOn(HTMLCanvasElement.prototype, "getBoundingClientRect").mockReturnValue(new DOMRect(0, 0, 200, 400));
  Object.assign(HTMLElement.prototype, { setPointerCapture() {} });
  Object.assign(HTMLDialogElement.prototype, {
    showModal(this: HTMLDialogElement) {
      this.open = true;
    },
    close(this: HTMLDialogElement) {
      this.open = false;
      this.dispatchEvent(new Event("close"));
    },
  });
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("the page of a phone", () => {
  it("opens it at once for whoever has just pressed Open, and only once", async () => {
    begins();
    await show();
    expect(opened()).toBe(1);
    expect(Socket.all.map((s) => s.url)).toEqual(["wss://build.example/v1/demos/d1/view"]);
    expect(sessionStorage.getItem("iogrid-phone-begins")).toBeNull();
  });

  it("spends nothing for whoever only has its address", async () => {
    await show();
    expect(screen.getByRole("heading", { name: "For Ada" })).toBeVisible();
    expect(screen.getByText("It uses tokens by the minute, until you pause it.")).toBeVisible();
    expect(opened()).toBe(0);
    await press("Open");
    expect(opened()).toBe(1);
    expect(Socket.all).toHaveLength(1);
  });

  it("does not take the mark of another phone for its own", async () => {
    sessionStorage.setItem("iogrid-phone-begins", "b".repeat(32));
    await show();
    expect(opened()).toBe(0);
  });

  it("goes back to a phone that runs, after it was loaded again", async () => {
    state = "running";
    await show();
    await waitFor(() => expect(Socket.all).toHaveLength(1));
  });

  it("speaks to its owner, and never of a demo", async () => {
    begins();
    await show();
    const all = [document.body.textContent, document.title];
    expect(screen.getByRole("progressbar", { name: "Start of the phone" })).toBeVisible();
    await press("Stop waiting");
    all.push(document.body.textContent);
    await press("Keep going");
    await picture();
    await press("Menu");
    all.push(document.body.textContent, document.title);
    expect(screen.getByText("If you only close this page, the phone goes on, and goes on using tokens.")).toBeInTheDocument();
    await say({ t: "warning", reason: "no_credit", seconds: 300 });
    expect(screen.getByText(/your tokens are nearly used up/)).toBeInTheDocument();
    all.push(document.body.textContent);
    expect(all.join(" ")).not.toMatch(/demo|maker|visitor|deleted/i);
  });

  it("also while the phone cannot be reached, and until his pause is heard", async () => {
    begins();
    await show();
    await act(async () => Socket.all[0]!.onopen!());
    await say({ t: "demo", ...demo, state: "running" });
    await say({ t: "state", state: "away" });
    const all = [document.body.textContent];
    expect(screen.getByRole("status")).toHaveTextContent(/lost its connection\. The phone goes on by itself, .* You can wait, or pause it\.$/);
    await picture();
    await say({ t: "state", state: "away" });
    expect(screen.getAllByText(/ You can wait, or pause it\.$/), "over the picture, and for a screen reader").toHaveLength(2);
    vi.useFakeTimers();
    await press("Pause it");
    all.push(document.body.textContent);
    await act(async () => screen.getAllByRole("button", { name: "Pause it" }).at(-1)!.click());
    expect(Socket.all[0]!.sent.at(-1)).toEqual({ t: "end" });
    expect(document.title).toMatch(/^Pausing the phone/);
    expect(screen.getAllByText("We are pausing your phone.")).toHaveLength(2);
    await act(async () => void (await vi.advanceTimersByTimeAsync(3100)));
    expect(screen.getAllByText(/^Your phone is not paused yet: we do not reach its Mac\. .* until you read that it is paused\.$/)).toHaveLength(2);
    all.push(document.body.textContent, document.title);
    await act(async () => Socket.all.at(-1)!.onclose!({ code: 1006 }));
    await act(async () => void (await vi.advanceTimersByTimeAsync(3100)));
    all.push(document.body.textContent);
    expect(all.join(" ")).not.toMatch(/demo|maker|visitor|deleted|end it/i);
    vi.useRealTimers();
  });

  it.each<[Partial<Phone>, string]>([
    [{ keeps_data: true }, "You can wait, or pause it and open it on another Mac, as it was saved last."],
    [{ keeps_data: false }, "You can wait, or pause it."],
  ])("says what he can do when its Mac has no line: %j", async (part, words) => {
    more = part;
    begins();
    await show();
    await say({ t: "demo", ...demo, state: "running" });
    await say({ t: "state", state: "away" });
    expect(screen.getByRole("status")).toHaveTextContent(words);
    expect(screen.getByRole("status").textContent!.endsWith(words)).toBe(true);
  });

  it("goes on with a pause that nobody has heard, after a reload, and not after a new Open", async () => {
    begins();
    await show();
    await press("Stop waiting");
    await press("Pause it");
    cleanup();
    state = "running";
    await show();
    await waitFor(() => expect(Socket.all).toHaveLength(2));
    await say({ t: "demo", ...demo, state: "running" });
    expect(Socket.all.at(-1)!.sent).toContainEqual({ t: "end" });
    cleanup();
    begins();
    await show();
    await say({ t: "demo", ...demo, state: "running" });
    expect(Socket.all).toHaveLength(3);
    expect(Socket.all.at(-1)!.sent).not.toContainEqual({ t: "end" });
  });

  it("is paused only after a question, and says that it is", async () => {
    begins();
    await show();
    await act(async () => Socket.all[0]!.onopen!());
    await picture();
    await press("Menu");
    await press("Pause the phone");
    expect(screen.getByRole("heading", { name: "Pause the phone?" })).toBeInTheDocument();
    const said = Socket.all[0]!.sent.map((m) => m.t);
    expect(said).not.toContain("end");
    await press("Pause it");
    expect(Socket.all[0]!.sent.at(-1)).toEqual({ t: "end" });
    await say({ t: "demo", ...demo, state: "ended", reason: "ended_by_visitor" });
    expect(screen.getByRole("heading", { name: "Your phone is paused." })).toHaveFocus();
    expect(screen.getByRole("link", { name: "All my phones" })).toHaveAttribute("href", `/customer/phones?workspace=${WORKSPACE}`);
    expect(closed).not.toHaveBeenCalled();
    await press("Open again");
    expect(opened()).toBe(2);
  });

  it("closes its own window when it is paused, also from the page with all phones", async () => {
    window.name = `iogrid-phone-${ID}`;
    begins();
    await show();
    await picture();
    await say({ t: "demo", ...demo, state: "ended", reason: "paused" });
    expect(closed).toHaveBeenCalledOnce();
  });

  it.each([
    ["no_credit", "Your tokens are used up.", true],
    ["device_lost", "The Mac stopped responding.", false],
    ["start_failed", "The app did not start.", false],
    ["no_room", "There is no room to open it.", false],
    ["no_machine", "No Mac was free.", false],
    ["a_new_word", "Your phone has stopped.", false],
  ])("says why it has stopped: %s", async (reason, title, buys) => {
    window.name = `iogrid-phone-${ID}`;
    begins();
    await show();
    await say({ t: "demo", ...demo, state: "ended", reason });
    expect(screen.getByRole("heading", { name: title })).toHaveFocus();
    expect(closed, "he has to read it").not.toHaveBeenCalled();
    const link = screen.queryByRole("link", { name: "Buy tokens" });
    if (buys) expect(link).toHaveAttribute("href", `/customer/billing?workspace=${WORKSPACE}`);
    else expect(link).toBeNull();
    expect(screen.getByRole("button", { name: "Open again" })).toBeEnabled();
    await press("Close this window");
    expect(closed).toHaveBeenCalledOnce();
  });

  it.each([
    [404, "not_found", "This phone does not exist any more.", false],
    [409, "phone_deleted", "This phone is deleted. Bring it back first.", false],
    [503, "busy", "Too much is going on at the moment. Please try again in a minute.", true],
  ])("says why it does not open: %i %s", async (status, code, text, again) => {
    refused["POST /open"] = [status, code];
    begins();
    await show();
    expect(screen.getByRole("heading", { name: "The phone does not open." })).toHaveFocus();
    expect(screen.getByText(text)).toBeVisible();
    expect(screen.queryAllByRole("button", { name: "Open again" })).toHaveLength(again ? 1 : 0);
  });

  const data = { version: 7, saved_at: new Date(Date.now() - 1_000).toISOString() };
  const before = { version: 6, saved_at: new Date(Date.now() - 86_400_000).toISOString() };

  it("waits until all is saved, and then opens by itself", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    refused["POST /open"] = [409, "saving"];
    state = "saving";
    begins();
    await show();
    expect(screen.getByText("What you did last is being saved. Then your phone opens by itself.")).toBeVisible();
    expect(screen.getByRole("progressbar")).toBeVisible();
    await later(9_000);
    expect(opened(), "it only looks").toBe(1);
    expect(screen.queryByRole("button", { name: /Open|Start/ }), "a save takes some seconds").toBeNull();
    refused = {};
    state = "paused";
    await later(3_000);
    expect(chosen()).toEqual([undefined, undefined]);
    expect(Socket.all).toHaveLength(1);
  });

  it.each([
    ["the save takes long", { data }, 20_000, `Open as it was ${when(data.saved_at)}`],
    ["its Mac has gone", { data, last: { at: data.saved_at, reason: "device_lost" } }, 0, `Open as it was ${when(data.saved_at)}`],
    ["he has paused it, and its Mac had no line", { data, last: { at: data.saved_at, reason: "ended_by_visitor", away: true } }, 0, `Open as it was ${when(data.saved_at)}`],
    ["nothing is saved yet", { last: { at: data.saved_at, reason: "device_lost" } }, 0, "Start it fresh"],
  ])("lets him go on without the last save, and says what that costs: %s", async (_, part, ms, button) => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    refused["POST /open"] = [409, "saving"];
    state = "saving";
    const until = new Date(Date.now() + 1_000).toISOString();
    more = { ...part, saves_until: until };
    begins();
    await show();
    await later(ms);
    expect(screen.queryByText(/is being saved/) === null, "nobody knows that of a Mac that has gone").toBe(ms === 0);
    expect(screen.getByRole("button", { name: button })).toHaveAccessibleDescription(
      `We wait for the Mac at the longest until ${clock(until)}. If you open the phone now, everything that the Mac has not saved yet is lost.`,
    );
    refused = {};
    await press(button);
    expect(chosen()).toEqual([undefined, { now: true }]);
    expect(Socket.all).toHaveLength(1);
    await later(9_000);
    expect(opened(), "it is open, and nothing asks any more").toBe(2);
  });

  it("asks what to do when the phone does not start with what was saved last", async () => {
    refused["POST /open"] = [409, "data_unreadable"];
    more = { data, before, trouble: "unreadable" };
    begins();
    await show();
    expect(screen.getByRole("heading", { name: "For Ada does not start with what was saved last." })).toHaveFocus();
    expect(screen.getByText(/Anything you did after that is lost then/)).toBeVisible();
    await press("Try once more");
    expect(chosen().at(-1)).toEqual({ version: 7 });
    refused = {};
    await press(`Open as it was ${when(before.saved_at)}`);
    expect(chosen().at(-1)).toEqual({ version: 6 });
    expect(Socket.all).toHaveLength(1);
  });

  it("does not offer an older one that is not there", async () => {
    refused["POST /open"] = [409, "data_unreadable"];
    more = { data, trouble: "unreadable" };
    begins();
    await show();
    expect(screen.getByText(/there is nothing older/)).toBeVisible();
    expect(screen.queryByRole("button", { name: /Open as it was/ })).toBeNull();
    expect(screen.getByRole("button", { name: "Try once more" })).toBeEnabled();
  });

  it("says after the end what is saved, as soon as that is known", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    more = { keeps_data: true, data: before };
    begins();
    await show();
    await picture();
    state = "saving";
    await say({ t: "demo", ...demo, state: "ended", reason: "moving" });
    expect(screen.getByRole("heading", { name: "The Mac of your phone gets an update." })).toBeVisible();
    expect(screen.getByRole("status")).toHaveTextContent("What you did in it is being saved.");
    state = "paused";
    more = { keeps_data: true, data };
    await later(3_000);
    expect(screen.getByRole("status")).toHaveTextContent(`Saved ${when(data.saved_at)}. It opens as you left it.`);
    const asked = fetched.mock.calls.length;
    await later(9_000);
    expect(fetched.mock.calls.length, "then it asks no more").toBe(asked);
  });

  it.each<[Partial<Phone>, string]>([
    [{ keeps_data: true }, "It uses no tokens then. What you did in it is saved."],
    [{ keeps_data: false }, "It uses no tokens then. What you do in it is not saved: each time you open it, its app starts fresh."],
    [{ stays: false }, "It uses no tokens then. It is temporary, so it is gone then."],
  ])("says before the pause what becomes of it: %j", async (part, words) => {
    more = part;
    begins();
    await show();
    await picture();
    await press("Menu");
    await press("Pause the phone");
    expect(screen.getByText(words)).toBeInTheDocument();
  });

  it("says when somebody else's window has taken it, and takes it back", async () => {
    begins();
    await show();
    await act(async () => Socket.all[0]!.onclose!({ code: 4409 }));
    expect(screen.getByRole("heading", { name: "This phone is open in another tab or window." })).toBeVisible();
    await press("Use it here");
    expect(Socket.all).toHaveLength(2);
    expect(opened(), "it is the same opening").toBe(1);
  });
});
