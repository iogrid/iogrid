/** The page of a visitor, with a made-up service. web/tests/demo has the real one. */
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Demo } from "@/app/demo/demo";
import type { ToServer } from "@/lib/demo/protocol";

const REFERENCE = "r".repeat(43);
const demo = { state: "waiting", app: "Shop", place: 2, waited_seconds: 5 };
const started = { id: "d1", viewer_key: "k".repeat(43), ...demo };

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

let answer: () => Response | Promise<Response>;
const fetched = vi.fn((_url: string, _init: RequestInit) => Promise.resolve(answer()));
const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status });
const say = (m: object) => act(() => Socket.all.at(-1)!.onmessage!({ data: JSON.stringify(m) }));
const open = (hash: string) => {
  window.history.replaceState(null, "", `/demo${hash}`);
  return render(<Demo buildUrl="https://build.example" />);
};
/** The first picture comes, in JPEG. */
const picture = async () => {
  say({ t: "demo", ...demo, state: "running", left_seconds: 600 });
  say({ t: "hello", width: 200, height: 400, codec: "jpeg", device: "iPhone" });
  const data = Uint8Array.from({ length: 20 }, (_, i) => (i === 0 ? 2 : i === 1 ? 1 : 0)).buffer;
  await act(async () => Socket.all.at(-1)!.onmessage!({ data }));
  return screen.getByRole("application", { name: "Screen of Shop" });
};
const touches = () => Socket.all.at(-1)!.sent.flatMap((m) => (m.t === "touch" ? [`${m.phase} ${m.x} ${m.y}`] : []));
const press = async (name: string) => {
  await act(async () => {
    const button = screen.getByRole("button", { name });
    button.focus(); // as in a browser
    fireEvent.click(button);
  });
};

beforeEach(() => {
  sessionStorage.clear();
  Socket.all = [];
  fetched.mockClear();
  answer = () => json(201, started);
  vi.stubGlobal("fetch", fetched);
  vi.stubGlobal("WebSocket", Socket);
  // jsdom has no pictures, no layout and no dialogs.
  vi.stubGlobal("createImageBitmap", async () => ({ close() {} }));
  vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockReturnValue(null);
  vi.spyOn(HTMLCanvasElement.prototype, "getBoundingClientRect").mockReturnValue(new DOMRect(0, 0, 200, 400));
  Object.assign(HTMLCanvasElement.prototype, { setPointerCapture() {} });
  Object.assign(HTMLDialogElement.prototype, {
    showModal(this: HTMLDialogElement) {
      this.open = true;
    },
    close(this: HTMLDialogElement) {
      this.open = false;
      (document.activeElement as HTMLElement).blur(); // the button that opened it is gone in these tests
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

describe("a link to a demo", () => {
  it("starts nothing by itself, and leaves the address at once", async () => {
    open(`#${REFERENCE}`);
    expect(await screen.findByRole("button", { name: "Start" })).toBeEnabled();
    expect(screen.getByText(/see how many people and builds are before you/)).toBeVisible();
    expect(window.location.href).not.toContain(REFERENCE);
    expect(fetched).not.toHaveBeenCalled();
    expect(Socket.all).toHaveLength(0);

    await press("Start");
    expect(fetched).toHaveBeenCalledOnce();
    const [url, init] = fetched.mock.calls[0]!;
    expect([url, init.body, init.credentials]).toEqual(["https://build.example/v1/demos", `{"reference":"${REFERENCE}"}`, "omit"]);
    expect(Socket.all[0]!.url).toBe("wss://build.example/v1/demos/d1/view");
    expect(screen.getByRole("heading", { level: 1 })).toHaveFocus();
    expect(screen.getByRole("status")).toHaveTextContent("You are number 2 in the line.");
  });

  it.each(["", "#", "#short", `#${REFERENCE}x`])("without a whole reference there is no start: %j", async (hash) => {
    open(hash);
    expect(await screen.findByRole("heading", { name: "This link is not complete." })).toBeVisible();
    expect(screen.queryByRole("button")).toBeNull();
  });

  it.each([
    ["link_expired", "This link is over.", false],
    ["busy", "Too many people are here now.", true],
    ["a_new_word", "That did not work.", true],
  ])("says why not: %s", async (error, title, again) => {
    answer = () => json(503, { error });
    open(`#${REFERENCE}`);
    await press("Start");
    expect(screen.getByRole("heading", { name: title })).toHaveFocus();
    expect(screen.queryAllByRole("button", { name: "Start again" })).toHaveLength(again ? 1 : 0);
  });

  it("says when there is no connection", async () => {
    answer = () => Promise.reject(new TypeError("no network"));
    open(`#${REFERENCE}`);
    await press("Start");
    expect(screen.getByRole("heading", { name: "There is no connection." })).toBeVisible();
    answer = () => json(201, started);
    await press("Start again");
    expect(Socket.all).toHaveLength(1);
  });

  it("goes on with its demo after a reload", async () => {
    sessionStorage.setItem("iogrid-demo", JSON.stringify({ reference: REFERENCE, id: "d1", key: "k" }));
    open("");
    expect(Socket.all).toHaveLength(1);
    expect(fetched).not.toHaveBeenCalled();
  });

  it("another link in the same tab is another app", async () => {
    sessionStorage.setItem("iogrid-demo", JSON.stringify({ reference: REFERENCE, id: "d1", key: "k" }));
    open("");
    const other = "o".repeat(43);
    act(() => {
      window.history.replaceState(null, "", `/demo#${other}`);
      window.dispatchEvent(new HashChangeEvent("hashchange"));
    });
    expect(screen.getByRole("button", { name: "Start" })).toBeVisible();
    expect(sessionStorage.getItem("iogrid-demo")).toBe(`{"reference":"${other}"}`);
  });
});

describe("a demo", () => {
  beforeEach(async () => {
    open(`#${REFERENCE}`);
    await press("Start");
  });

  it("says what happens while the machine starts", () => {
    say({ t: "demo", ...demo, state: "starting", typical_start_seconds: 240, typical_of_starts: 20 });
    say({ t: "state", state: "installing" });
    expect(screen.getByRole("status")).toHaveTextContent("The app is being installed.");
    expect(screen.getByText(/last 20 starts took about 4 minutes/)).toBeVisible();
  });

  it("says how many builds are before him, and shows no work where there is none", () => {
    const works = () => document.querySelector(".animate-pulse");
    say({ t: "demo", ...demo, place: 1, machine: true, builds_before: 3 });
    expect(screen.getByRole("status")).toHaveTextContent("3 builds are before you.");
    expect(screen.getByText(/A build is an app that a Mac puts together/)).toBeVisible();
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Waiting to start Shop");
    expect(document.title).toBe("Waiting for a Mac — iogrid");
    expect(works()).toBeNull();
    say({ t: "demo", ...demo, place: 1, machine: true, builds_before: 0 });
    expect(screen.getByRole("status")).toHaveTextContent("It is your turn. We wait for a free Mac.");
    expect(screen.queryByText(/A build is/)).toBeNull();
    say({ t: "demo", ...demo, state: "starting" });
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Shop starts");
    expect(document.title).toBe("Your demo starts — iogrid");
    expect(works()).not.toBeNull();
  });

  it("says what becomes of the keyboard on the phone", async () => {
    await picture();
    expect(screen.getByText(/the one in the picture may go away\. Tap the field in the app to see it again\./)).toBeVisible();
  });

  it("the warning has a button that keeps it", async () => {
    say({ t: "demo", ...demo, state: "running", left_seconds: 600 });
    say({ t: "warning", reason: "idle", seconds: 30 });
    expect(screen.getByRole("alert")).toHaveTextContent("The demo ends in 30 seconds.");
    await press("I am still here");
    expect(Socket.all[0]!.sent.at(-1)).toEqual({ t: "stay" });
    say({ t: "warning", reason: "none", seconds: 0 });
    expect(screen.queryByRole("alert")).toBeNull();
    say({ t: "warning", reason: "time_over", seconds: 30 });
    expect(screen.queryByRole("button", { name: "I am still here" })).toBeNull();
  });

  it("a warning goes with its connection, and the title has it", () => {
    say({ t: "demo", ...demo, state: "running", left_seconds: 600 });
    say({ t: "warning", reason: "idle", seconds: 30 });
    expect(document.title).toBe("Are you still there? — iogrid");
    act(() => Socket.all[0]!.onclose!({ code: 1006 }));
    expect(screen.queryByRole("alert")).toBeNull();
    expect(document.title).not.toContain("still there");
  });

  it("says why it is over, and forgets the key", async () => {
    say({ t: "demo", ...demo, state: "ended", reason: "device_lost" });
    expect(document.title).toBe("The machine is gone. — iogrid");
    expect(screen.getByRole("heading", { name: "The machine is gone." })).toHaveFocus();
    expect(sessionStorage.getItem("iogrid-demo")).toBe(`{"reference":"${REFERENCE}"}`);
    await press("Start again");
    expect(fetched).toHaveBeenCalledTimes(2);
  });

  it("asks without the socket when that says nothing", async () => {
    answer = () => json(200, { ...demo, state: "ended", reason: "link_ended" });
    await act(async () => Socket.all[0]!.onclose!({ code: 1000 }));
    expect(screen.getByRole("heading", { name: "The link is closed." })).toBeVisible();
    const [url, init] = fetched.mock.calls.at(-1)!;
    expect([url, (init.headers as Record<string, string>).Authorization]).toEqual(["https://build.example/v1/demos/d1/state", `Bearer ${started.viewer_key}`]);
  });

  it("no finger stays down when the window is left", async () => {
    const canvas = await picture();
    fireEvent(canvas, new MouseEvent("pointerdown", { button: 0, clientX: 50, clientY: 100, bubbles: true }));
    expect(touches()).toEqual(["down 0.25 0.25"]);
    fireEvent(window, new Event("blur"));
    expect(touches()).toEqual(["down 0.25 0.25", "up 0.25 0.25"]);
  });

  it("taps with keys when that is switched on", async () => {
    const canvas = await picture();
    const sent = () => Socket.all[0]!.sent.at(-1);
    fireEvent.keyDown(canvas, { key: "Enter" });
    expect(sent()).toEqual({ t: "key", key: "enter" });
    expect(canvas.parentElement!.querySelectorAll("span")).toHaveLength(0);

    await press("Tap with keys");
    expect(canvas).toHaveFocus();
    expect(screen.getByText(/Enter taps/)).toHaveAttribute("role", "status");
    expect(canvas).toHaveAccessibleDescription(/arrow keys move the point\. Enter taps.*Shift and an arrow swipe/);
    expect(canvas.parentElement!.querySelectorAll("span")).toHaveLength(1);
    fireEvent.keyDown(canvas, { key: "Enter" });
    fireEvent.keyUp(canvas, { key: "Enter" });
    expect(touches()).toEqual(["down 0.5 0.5", "up 0.5 0.5"]);
    fireEvent.keyDown(canvas, { key: "a" });
    expect(sent()).toEqual({ t: "text", text: "a" });
    // The focus goes away while Enter is held.
    fireEvent.keyDown(canvas, { key: "Enter" });
    fireEvent.blur(canvas);
    expect(touches().at(-1)).toBe("up 0.5 0.5");

    await press("Tap with keys");
    expect(screen.queryByText(/Enter taps/)).toBeNull();
    fireEvent.keyDown(canvas, { key: "ArrowUp" });
    expect(sent()).toEqual({ t: "key", key: "arrow-up" });
  });

  it("the question before the end stays when the picture comes, and leaves the keyboard on it", async () => {
    await press("Stop waiting");
    const goOn = screen.getByRole("button", { name: "Go on" });
    goOn.focus();
    const canvas = await picture();
    expect(goOn).toHaveFocus();
    expect(goOn.closest("dialog")).toHaveAttribute("open");
    await press("Go on");
    expect(canvas).toHaveFocus();
  });

  it("ends when the server says so", async () => {
    await press("Stop waiting");
    await press("End it");
    expect(Socket.all[0]!.sent.at(-1)).toEqual({ t: "end" });
    say({ t: "demo", ...demo, state: "ended", reason: "ended_by_visitor" });
    expect(screen.getByText("The machine is deleted, with everything that you typed.")).toBeVisible();
  });

  it("says it again when the line comes back, and promises only what is sure", async () => {
    vi.useFakeTimers();
    act(() => Socket.all[0]!.onclose!({ code: 1006 }));
    await press("Stop waiting");
    await press("End it");
    await act(async () => void (await vi.advanceTimersByTimeAsync(1000)));
    expect(Socket.all).toHaveLength(2);
    expect(Socket.all[1]!.sent).toEqual([]);
    say({ t: "demo", ...demo });
    expect(Socket.all[1]!.sent).toEqual([{ t: "end" }]);
    await act(async () => void (await vi.advanceTimersByTimeAsync(2000)));
    expect(screen.getByRole("heading", { name: "You have ended the demo." })).toBeVisible();
    expect(screen.getByText(/no answer yet.* deleted within half a minute/)).toBeVisible();
  });

  it("open in another tab: here or there", async () => {
    act(() => Socket.all[0]!.onclose!({ code: 4409 }));
    await press("Use it here");
    expect(Socket.all).toHaveLength(2);
  });

  it("a network without sockets gets its own sentence", async () => {
    vi.useFakeTimers();
    answer = () => json(200, { ...demo, state: "waiting" });
    for (let i = 0; i < 4; i++) {
      await act(async () => {
        Socket.all.at(-1)!.onclose!({ code: 1006 });
        await vi.advanceTimersByTimeAsync(10_000);
      });
    }
    vi.useRealTimers();
    expect(screen.getByText(/does not let this page keep a connection open/)).toBeVisible();
  });
});
