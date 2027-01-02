/** The page of a visitor, with a made-up service. web/tests/demo has the real one. */
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Demo } from "@/app/demo/demo";
import type { ToServer } from "@/lib/demo/protocol";
import { VISITOR } from "@/lib/demo/voice";

/** The time zone of this machine, which the page says behind its key. */
const itsZone = { t: "zone", name: expect.any(String) };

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
    const said = JSON.parse(m) as ToServer;
    if (said.t !== "line") this.sent.push(said); // that one is demo-connection.test.ts's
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
const picture = async (more: object = {}) => {
  say({ t: "demo", ...demo, ...more, state: "running" });
  say({ t: "hello", width: 200, height: 400, codec: "jpeg", device: "iPhone", ...more });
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

const has = (name: string) => screen.queryByRole("button", { name }) !== null;
/** On a phone all of it lies in the menu behind the dot, and what few need behind "More" in there. On a computer that is above the phone, with the rest. */
const choose = async (name: string) => {
  if (has("Menu")) await press("Menu");
  if (!has(name)) await press("More");
  await press(name);
};

/** The line is gone, and the page tries again at once. */
const lose = () => {
  act(() => Socket.all.at(-1)!.onclose!({ code: 1006 }));
  act(() => void window.dispatchEvent(new Event("online")));
};

/** The browser shows the page, or something else. */
const visible = (now: boolean) => {
  vi.spyOn(document, "visibilityState", "get").mockReturnValue(now ? "visible" : "hidden");
  return act(async () => void document.dispatchEvent(new Event("visibilitychange")));
};
const isPhone = () => {
  vi.stubGlobal("matchMedia", (what: string) => ({ matches: what === "(pointer: coarse)" }));
  size(390, 844);
};
/** So large is the page. */
const size = (innerWidth: number, innerHeight: number) => Object.assign(window, { innerWidth, innerHeight });

beforeEach(() => {
  // The made-up relay says nothing between two words of a test, and after six such seconds the page opens a second connection
  // (lib/demo/connection.ts). So this clock stands until a test moves it.
  vi.useFakeTimers({ toFake: ["setInterval", "clearInterval", "Date"] });
  sessionStorage.clear();
  localStorage.clear();
  size(1024, 768);
  Socket.all = [];
  fetched.mockReset(); // also of an answer that a test which was cut has not used
  answer = () => json(201, started);
  vi.stubGlobal("fetch", fetched);
  vi.stubGlobal("WebSocket", Socket);
  // This browser opens no window: then a computer has the phone in this page. The other way: demo-own-window.test.tsx.
  vi.spyOn(window, "open").mockReturnValue(null);
  // jsdom has no pictures, no layout and no dialogs.
  vi.stubGlobal("createImageBitmap", async () => ({ close() {} }));
  vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockReturnValue(null);
  vi.spyOn(HTMLCanvasElement.prototype, "getBoundingClientRect").mockReturnValue(new DOMRect(0, 0, 200, 400));
  Object.assign(HTMLElement.prototype, { setPointerCapture() {} });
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
    expect(await screen.findByRole("button", { name: "Open" })).toBeEnabled();
    expect(screen.getByText(/see how many others are before you/)).toBeVisible();
    expect(screen.getByRole("heading", { level: 1 }), "nobody knows yet for which phone it is").toHaveTextContent("Try an app in your browser");
    expect(window.location.href).not.toContain(REFERENCE);
    expect(fetched).not.toHaveBeenCalled();
    expect(Socket.all).toHaveLength(0);

    await press("Open");
    expect(fetched).toHaveBeenCalledOnce();
    const [url, init] = fetched.mock.calls[0]!;
    expect([url, init.body, init.credentials]).toEqual(["https://build.example/v1/demos", `{"reference":"${REFERENCE}"}`, "omit"]);
    expect(Socket.all[0]!.url).toBe("wss://build.example/v1/demos/d1/view");
    expect(screen.getByRole("heading", { level: 1 })).toHaveFocus();
    expect(screen.getByRole("status")).toHaveTextContent("1 other is before you.");
  });

  it("does not mind what a messenger has put behind it", async () => {
    open(`#${REFERENCE}).`);
    await press("Open");
    expect(fetched.mock.calls[0]![1].body).toBe(`{"reference":"${REFERENCE}"}`);
  });

  it.each(["", "#", "#short", `#${REFERENCE}x`])("without a whole reference there is no start: %j", async (hash) => {
    open(hash);
    expect(await screen.findByRole("heading", { name: "This link is incomplete." })).toBeVisible();
    expect(screen.queryByRole("button")).toBeNull();
  });

  it.each([
    ["link_expired", "This link has expired.", false],
    ["busy", "Too many people are here right now.", true],
    ["a_new_word", "That did not work.", true],
  ])("says why not: %s", async (error, title, again) => {
    answer = () => json(503, { error });
    open(`#${REFERENCE}`);
    await press("Open");
    expect(screen.getByRole("heading", { name: title })).toHaveFocus();
    expect(screen.queryAllByRole("button", { name: "Start again" })).toHaveLength(again ? 1 : 0);
  });

  it("says when there is no connection", async () => {
    answer = () => Promise.reject(new TypeError("no network"));
    open(`#${REFERENCE}`);
    await press("Open");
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

  it("a reload while the Mac has no connection says how it stands, and how to end it", async () => {
    sessionStorage.setItem("iogrid-demo", JSON.stringify({ reference: REFERENCE, id: "d1", key: "k" }));
    open("");
    say({ t: "demo", ...demo, state: "running" });
    expect(screen.getByRole("progressbar")).toBeVisible();
    say({ t: "state", state: "away" });
    expect(screen.getByRole("heading", { level: 1 }), "it runs").toHaveTextContent(/^Shop$/);
    expect(screen.getByRole("status")).toHaveTextContent(/^The Mac that has this phone has lost its connection\. The phone goes on by itself/);
    expect(screen.queryByRole("progressbar"), "nobody knows how long it takes").toBeNull();
    await press("End the demo");
    await press("End it");
    expect(Socket.all[0]!.sent.at(-1)).toEqual({ t: "end" });
  });

  it("another link in the same tab is another app", async () => {
    sessionStorage.setItem("iogrid-demo", JSON.stringify({ reference: REFERENCE, id: "d1", key: "k" }));
    open("");
    const other = "o".repeat(43);
    act(() => {
      window.history.replaceState(null, "", `/demo#${other}`);
      window.dispatchEvent(new HashChangeEvent("hashchange"));
    });
    expect(screen.getByRole("button", { name: "Open" })).toBeVisible();
    expect(sessionStorage.getItem("iogrid-demo")).toBe(`{"reference":"${other}"}`);
  });

  it("the same link once more in the same tab does not hide why the demo ended", async () => {
    open(`#${REFERENCE}`);
    await press("Open");
    say({ t: "demo", ...demo, state: "ended", reason: "ended_by_visitor" });
    act(() => {
      window.history.replaceState(null, "", `/demo#${REFERENCE}`);
      window.dispatchEvent(new HashChangeEvent("hashchange"));
    });
    expect(screen.getByRole("heading", { name: "You have ended the demo." })).toBeVisible();
    expect(window.location.hash, "and it leaves the address again").toBe("");
  });

  // A backslash behind it: some programs put one there when they turn an address into a link.
  it.each(["", "\\", "\\n"])("the link stays in nothing that the history of the browser holds, and the framework keeps its own state (%j)", (behind) => {
    const address = `/demo#${REFERENCE}${behind}`;
    window.history.replaceState({ tree: ["", address], n: 1 }, "", address);
    render(<Demo buildUrl="https://build.example" />);
    expect(window.location.hash).toBe("");
    expect(window.history.state).toEqual({ tree: ["", "/demo"], n: 1 });
  });

  it("back at a demo that is over he can open a new one. Who was told of his demo hears that it is gone", async () => {
    sessionStorage.setItem("iogrid-demo", JSON.stringify({ reference: REFERENCE, id: "d1", key: "k" }));
    open("");
    act(() => Socket.all[0]!.onclose!({ code: 4401 }));
    expect(screen.queryByText("This demo no longer exists.")).toBeNull();
    expect(sessionStorage.getItem("iogrid-demo")).toBe(`{"reference":"${REFERENCE}"}`);
    await press("Open");
    say({ t: "demo", ...demo });
    act(() => Socket.all[1]!.onclose!({ code: 4401 }));
    expect(screen.getByRole("heading", { name: "This demo no longer exists." })).toBeVisible();
  });
});

const HE_KEEPS_IT_ON = "Stay on this page, and touch it now and then to keep your screen on.";

describe("the screen of a phone", () => {
  class Lock extends EventTarget {
    released = false;
    async release() {
      this.released = true;
      this.dispatchEvent(new Event("release"));
    }
  }
  let locks: Lock[];
  const request = vi.fn();
  beforeEach(() => {
    locks = [];
    request.mockReset().mockImplementation(async () => {
      locks.push(new Lock());
      return locks.at(-1);
    });
    isPhone();
    vi.stubGlobal("navigator", Object.assign(Object.create(navigator) as Navigator, { wakeLock: { request } }));
  });

  it("stays on from the tap on Open to the end", async () => {
    open(`#${REFERENCE}`);
    expect(request).not.toHaveBeenCalled();
    let asked = 0;
    fetched.mockImplementationOnce(() => {
      asked = request.mock.calls.length; // Safari gives it only in the click
      return Promise.resolve(answer());
    });
    await press("Open");
    expect([asked, locks.length]).toEqual([1, 1]);
    say({ t: "demo", ...demo, away_seconds: 300 });
    expect(screen.getByText("Stay on this page: it keeps your screen on.")).toBeVisible();
    // He looks at a message: the browser takes the lock away.
    await act(() => locks[0]!.release());
    expect(screen.getByText(HE_KEEPS_IT_ON)).toBeVisible();
    await visible(false);
    expect(locks).toHaveLength(1);
    await visible(true);
    expect(locks).toHaveLength(2);
    say({ t: "demo", ...demo, state: "ended", reason: "left" });
    expect(locks[1]!.released).toBe(true);
    await visible(true);
    expect(locks).toHaveLength(2);
  });

  it("after a refusal the next tap asks again, and a start that fails lets it go", async () => {
    request.mockRejectedValueOnce(new DOMException("", "NotAllowedError"));
    sessionStorage.setItem("iogrid-demo", JSON.stringify({ reference: REFERENCE, id: "d1", key: "k" }));
    open("");
    await act(async () => {});
    expect([request.mock.calls.length, locks.length]).toEqual([1, 0]);
    // It says so, and what he has to do.
    say({ t: "demo", ...demo, state: "starting", away_seconds: 120 });
    expect(screen.getByText(HE_KEEPS_IT_ON)).toBeVisible();
    await act(async () => void fireEvent.click(document.body));
    expect(locks).toHaveLength(1);
    expect(screen.getByText(/^Stay on this page/)).toBeVisible();
    cleanup();
    expect(locks[0]!.released).toBe(true);

    answer = () => json(503, { error: "busy" });
    open(`#${"o".repeat(43)}`);
    await press("Open");
    expect(locks.at(-1)!.released).toBe(true);
  });

  it("a lock that comes after the end is given back", async () => {
    let give = () => {};
    const late = new Lock();
    request.mockReturnValueOnce(new Promise((done) => (give = () => done(late))));
    open(`#${REFERENCE}`);
    await press("Open");
    say({ t: "demo", ...demo, state: "ended", reason: "left" });
    await act(async () => give());
    expect(late.released).toBe(true);
  });

  it("a browser without such a lock says the same, and a computer needs none", async () => {
    vi.stubGlobal("navigator", Object.assign(Object.create(navigator) as Navigator, { wakeLock: undefined }));
    open(`#${REFERENCE}`);
    await press("Open");
    expect(screen.getByText(HE_KEEPS_IT_ON)).toBeVisible();
    cleanup();
    sessionStorage.clear();
    localStorage.clear();
    vi.stubGlobal("matchMedia", () => ({ matches: false }));
    open(`#${REFERENCE}`);
    await press("Open");
    expect(screen.getByText(/^Leave this open\. You can do something else meanwhile/)).toBeVisible();
  });
});

describe("on a phone the app has the whole screen", () => {
  const full = () => document.querySelector("[data-full]")?.getAttribute("data-full");
  const buttons = () => screen.getAllByRole("button").map((b) => b.getAttribute("aria-label") ?? b.textContent!.trim());
  const sheet = () => screen.getByRole("button", { hidden: true, name: "Close the menu" }).closest("dialog")!;
  const sent = () => Socket.all.at(-1)!.sent;
  const later = (ms = 30) => act(() => new Promise((done) => setTimeout(done, ms)));
  const stepped = () => new Promise<void>((done) => window.addEventListener("popstate", () => done(), { once: true }));
  const back = () => {
    const there = stepped();
    window.history.back();
    return act(() => there);
  };
  const ask = vi.fn(async () => {});
  const leave = vi.fn(async () => {});
  let whole: Element | null;
  beforeEach(() => {
    isPhone();
    whole = null;
    ask.mockReset().mockImplementation(async () => {
      whole = document.documentElement;
    });
    leave.mockReset().mockImplementation(async () => {
      whole = null;
    });
    Object.defineProperties(document, {
      fullscreenEnabled: { configurable: true, value: true },
      fullscreenElement: { configurable: true, get: () => whole },
      exitFullscreen: { configurable: true, value: leave },
    });
    Object.assign(document.documentElement, { requestFullscreen: ask });
  });
  afterEach(async () => {
    vi.useRealTimers();
    const there = (window.history.state as { demo?: boolean } | null)?.demo;
    const gone = stepped();
    cleanup();
    for (const name of ["fullscreenEnabled", "fullscreenElement", "exitFullscreen"]) Reflect.deleteProperty(document, name);
    Reflect.deleteProperty(document.documentElement, "requestFullscreen");
    // The entry in the history goes too. After a test that was cut it can stay: that holds up nobody, and never the clean-up of the whole file.
    if (there) await Promise.race([gone, new Promise((done) => setTimeout(done, 1_000))]);
  });
  const begin = async (more: object = {}) => {
    open(`#${REFERENCE}`);
    await press("Open");
    return picture(more);
  };

  it("one tap, and from there on nothing of a website: first the bar, then the app and one button", async () => {
    open(`#${REFERENCE}`);
    expect(await screen.findByRole("button", { name: "Open" })).toBeEnabled();
    expect(full(), "no website from the first moment").toBe("wait");
    expect(buttons()).toEqual(["Open", "How this works"]);
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Try an app");
    let given = (_: Response) => {};
    answer = () => new Promise((done) => (given = done));
    let asked = 0;
    fetched.mockImplementationOnce(() => {
      asked = ask.mock.calls.length; // a browser gives it only in the tap
      return Promise.resolve(answer());
    });
    await press("Open");
    expect([asked, full()]).toEqual([1, "wait"]);
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("The app is starting");
    expect(screen.getByRole("progressbar")).toBeVisible();
    await act(async () => given(json(201, started)));
    expect(full()).toBe("wait");
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Waiting to start Shop");
    expect(buttons()).toEqual(["Stop waiting"]);

    expect(await picture()).toHaveFocus();
    expect(full()).toBe("app");
    expect(buttons()).toEqual(["Menu"]);
    expect(screen.queryByRole("heading")).toBeNull();
    expect(screen.queryByRole("progressbar")).toBeNull();
    expect(document.title).toContain("Shop");
  });

  it("before the start he can read what he has a right to know, and send everything through iogrid", async () => {
    open(`#${REFERENCE}`);
    const start = screen.getByRole("button", { name: "Open" });
    expect(start).toHaveAccessibleDescription(/that machine and the app can see your internet address \(IP address\)\.$/);
    expect(screen.queryByRole("checkbox")).toBeNull();
    await press("How this works");
    const how = within(screen.getByRole("dialog", { name: "How this works" }));
    expect(how.getByText(/^You tap Open\. Nothing happens before that\.$/)).toBeVisible();
    expect(how.getByText(/^A simulated Android phone has no Google services/)).toBeVisible();
    expect(how.getAllByRole("link").map((a) => a.getAttribute("href"))).toEqual(["/", "/privacy", "/terms"]);
    fireEvent.click(how.getByRole("checkbox", { name: "Send everything through iogrid instead" }));
    await press("Close");
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(start, "the sentence stays true").toHaveAccessibleDescription(/does not see your internet address/);
    expect(JSON.parse(sessionStorage.getItem("iogrid-demo")!)).toMatchObject({ apart: true });
    expect(fetched).not.toHaveBeenCalled();
  });

  it("while he waits there is one line below the steps, and no time that nobody has said", async () => {
    open(`#${REFERENCE}`);
    await press("Open");
    say({ t: "demo", ...demo, platform: "android", state: "starting", start_up_to_seconds: 240 });
    const steps = screen.getAllByRole("listitem").at(-1)!.closest("ol")!;
    const wait = steps.closest("[data-full]")!;
    const after = wait.textContent!.slice(wait.textContent!.indexOf(steps.textContent!) + steps.textContent!.length);
    expect(after).toMatch(/^(Stay on this page: it keeps your screen on\.|Stay on this page, and touch it now and then to keep your screen on\.) ?Stop waiting/);
    expect(wait).not.toHaveTextContent(/Google|come back within/);
  });

  it("a full screen that is refused, or never answered, holds up no start", async () => {
    ask.mockRejectedValue(new TypeError("no"));
    await begin();
    expect(full()).toBe("app");
    cleanup();
    sessionStorage.clear();
    localStorage.clear();
    ask.mockReturnValue(new Promise(() => {}));
    await begin();
    expect(full()).toBe("app");
  });

  it("an iPhone or iPad is not asked, and is told of the Home Screen before the start", async () => {
    vi.stubGlobal("navigator", Object.assign(Object.create(navigator) as Navigator, { standalone: false }));
    open(`#${REFERENCE}`);
    expect(screen.queryByText("Without the bars of Safari"), "not before he asks").toBeNull();
    await press("How this works");
    const tip = screen.getByText("Without the bars of Safari").closest("details")!;
    const turn = async (on: boolean) => {
      tip.open = on;
      await later();
    };
    // Only while he reads it the address is a whole link again: that is what the Home Screen keeps.
    await turn(true);
    expect(window.location.hash).toBe(`#${REFERENCE}`);
    await turn(false);
    expect(window.location.hash).toBe("");
    await turn(true);
    await press("Close");
    expect(window.location.hash).toBe("");
    await press("Open");
    await picture();
    fireEvent.touchEnd(window);
    expect(ask).not.toHaveBeenCalled();
    cleanup();
    sessionStorage.clear();
    localStorage.clear();
    vi.stubGlobal("navigator", Object.assign(Object.create(navigator) as Navigator, { standalone: true }));
    open(`#${REFERENCE}`);
    expect(await screen.findByRole("button", { name: "Open" })).toBeEnabled();
    await press("How this works");
    expect(screen.queryByText("Without the bars of Safari"), "he is there").toBeNull();
  });

  it("after a reload the next touch on the app asks for the full screen, once, and never a touch on a control", async () => {
    sessionStorage.setItem("iogrid-demo", JSON.stringify({ reference: REFERENCE, id: "d1", key: "k" }));
    open("");
    const app = await picture();
    expect(ask).not.toHaveBeenCalled();
    fireEvent.touchEnd(screen.getByRole("button", { name: "Menu" }));
    await press("Menu");
    fireEvent.touchEnd(within(sheet()).getByRole("heading"));
    expect(ask, "what it opens would lie under the full screen").not.toHaveBeenCalled();
    await press("Close the menu");
    fireEvent.touchEnd(app);
    expect(ask).toHaveBeenCalledOnce();
    whole = null; // he does not want it
    fireEvent.touchEnd(app);
    expect(ask).toHaveBeenCalledOnce();
  });

  it("the full screen lies over what was open before it, so that comes on top again", async () => {
    await begin();
    const change = (to: Element | null) => {
      whole = to;
      act(() => void document.dispatchEvent(new Event("fullscreenchange")));
    };
    change(null);
    const shown = vi.spyOn(HTMLDialogElement.prototype, "showModal");
    change(document.documentElement);
    expect(shown, "nothing is open").not.toHaveBeenCalled();
    change(null);
    await press("Menu");
    change(document.documentElement);
    expect(shown.mock.contexts).toEqual([sheet(), sheet()]);
    await press("End the demo");
    const question = screen.getByRole("button", { name: "End it" }).closest("dialog")!;
    change(null);
    change(document.documentElement);
    expect(shown.mock.contexts.slice(2)).toEqual([question, question]);
    expect([question.open, sheet().open]).toEqual([true, false]);
    shown.mockRestore();
  });

  it("the menu has all the rest, and what is chosen closes it", async () => {
    const app = await begin();
    const menu = sheet();
    await press("Menu");
    expect(menu.open).toBe(true);
    expect(menu, "no clock").toHaveTextContent(/^Shop/);
    expect(within(menu).queryByRole("timer")).toBeNull();
    const usual = ["Menu", "Close the menu", "Turn", "Keyboard", "Paste", "Open link", "Restart app", "More"];
    expect(buttons(), "each is a sign and one or two words").toEqual([...usual, "End the demo"]);
    for (const [name, line] of [["Turn", /^Turns the phone\./], ["Paste", /^Types what you have copied/], ["Restart app", /^If the app hangs/], ["End the demo", /If you only close this page, the phone goes on/]] as const) {
      expect(screen.getByRole("button", { name }), "the sentence is for whoever asks for it").toHaveAccessibleDescription(line);
    }
    expect(menu.querySelectorAll("li p, li small"), "and stands nowhere").toHaveLength(0);
    expect(screen.getByRole("button", { name: "More" })).toHaveAttribute("aria-expanded", "false");
    await press("More");
    expect(buttons(), "what few need").toEqual([...usual, "Two fingers", "Tap with keys", "Move button", "End the demo"]);
    expect(within(menu).getByText("Good to know").closest("details")).not.toHaveAttribute("open");
    expect(menu).toHaveTextContent(/Connection: through iogrid$/);
    await press("Turn");
    expect([menu.open, sent().at(-1)]).toEqual([false, { t: "rotate", to: "landscape" }]);
    expect(app).toHaveFocus();
    await press("Menu");
    expect(screen.queryByRole("button", { name: "Two fingers" }), "folded again").toBeNull();
    await press("Restart app");
    expect(sent().at(-1)).toEqual({ t: "restart" });
    expect(screen.getAllByText("The app is opening."), "over the picture, and for a screen reader").toHaveLength(2);
    say({ t: "state", state: "running" });
    whole = null;
    act(() => void document.dispatchEvent(new Event("fullscreenchange")));
    await press("Menu");
    await press("Full screen");
    expect(ask).toHaveBeenCalledTimes(2);
    await press("Menu");
    await press("End the demo");
    expect(menu.open).toBe(false);
    await press("End it");
    expect(sent().at(-1)).toEqual({ t: "end" });
  });

  describe("a link for the app", () => {
    const over = () => screen.queryByText(/^(The phone opens the link|The link is open|The app does not open|The phone could not open|Nothing came back)/);
    const link = "example://connect?to=a&ask=b";
    const ask = async (typed = link) => {
      await choose("Open link");
      const field = screen.getByRole("textbox", { name: /^A link of the app itself/ });
      fireEvent.input(field, { target: { value: typed } });
      await press("Open the link");
      return field as HTMLInputElement;
    };

    it("goes to the phone as it is, and nowhere else", async () => {
      const app = await begin();
      const at = window.location.href;
      const field = await ask(` ${link}\n`);
      expect(sent().at(-1)).toEqual({ t: "link", id: 1, link });
      expect(field.closest("dialog")!.open, "the app is under it").toBe(false);
      expect(app).toHaveFocus();
      expect(over()).toHaveTextContent("The phone opens the link.");
      say({ t: "link", id: 7, is: "failed" });
      expect(over(), "the answer to another").toHaveTextContent("The phone opens the link.");
      say({ t: "link", id: 1, is: "opened" });
      expect(over()).toHaveTextContent("The link is open. If the phone asks first, tap Open there.");
      expect(field, "it can hold a secret").toHaveValue("");
      expect([window.location.href, JSON.stringify([{ ...localStorage }, { ...sessionStorage }])]).toEqual([at, expect.not.stringContaining("example:")]);
      await ask("example:again");
      expect(sent().at(-1)).toEqual({ t: "link", id: 2, link: "example:again" });
    });

    it.each([
      ["", /^Please put in a link first/],
      ["https://example.com/a", /^This is the address of a web page/],
      ["example.com/a", /^A link of an app begins with its own word and a colon/],
      ["example://a b", /^A link has no spaces/],
      ["example://é", /^A link has no spaces/],
      ["example:" + "a".repeat(2041), /^This link is too long/],
      ["example:" + '"'.repeat(2000), /^This link is too long/],
    ])("%.30j is none, and he reads why", async (typed, why) => {
      await begin();
      const before = sent().length;
      const field = await ask(typed);
      expect(sent()).toHaveLength(before);
      expect(field).toHaveFocus();
      expect(field).toBeInvalid();
      expect(field).toHaveAccessibleDescription(why);
      fireEvent.input(field, { target: { value: "example:" + "a".repeat(2040) } });
      expect(field).toBeValid();
      await press("Open the link");
      expect(sent()).toHaveLength(before + 1);
    });

    it("that is not one of the app, or that fails: he can change it", async () => {
      const app = await begin();
      const field = await ask();
      say({ t: "link", id: 1, is: "not_of_this_app" });
      expect(over()).toHaveTextContent(/^The app does not open this link\./);
      await press("Change the link");
      expect(field.closest("dialog")!.open).toBe(true);
      expect(field).toHaveValue(link);
      await press("Open the link");
      say({ t: "link", id: 2, is: "failed" });
      expect(over()).toHaveTextContent(/^The phone could not open the link\./);
      await press("Close");
      expect(over()).toBeNull();
      expect(app).toHaveFocus();
    });

    it("that no phone answers, because it does not know it yet", async () => {
      await begin();
      vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
      try {
        await ask();
        act(() => void vi.advanceTimersByTime(14_000));
        expect(over()).toHaveTextContent("The phone opens the link.");
        act(() => void vi.advanceTimersByTime(1_000));
        expect(over()).toHaveTextContent(/^Nothing came back about the link\. This phone may not be able to open links yet\./);
        say({ t: "link", id: 1, is: "opened" });
        expect(over(), "a late answer counts").toHaveTextContent(/^The link is open\./);
        act(() => void vi.advanceTimersByTime(8_000));
        expect(over()).toBeNull();
      } finally {
        vi.useRealTimers();
      }
    });
  });

  describe("what he has copied on his own device", () => {
    const LONG = `https://example.org/${"a".repeat(400)}?to=ü`;
    const pasted = () => sent().flatMap((m) => (m.t === "text" ? [m.text] : [])).join("");
    const paste = (at: Element, text = LONG) => fireEvent.paste(at, { clipboardData: { getData: () => text } });
    const copied = (readText?: () => Promise<string>) => vi.stubGlobal("navigator", Object.create(navigator, { clipboard: { value: readText && { readText } } }));

    it("goes into the app with the keys, wherever the focus is on the page", async () => {
      open(`#${REFERENCE}`);
      await press("Open");
      paste(document.body);
      const app = await picture();
      expect(pasted(), "there was no app yet").toBe("");
      expect(app).toHaveFocus();
      expect(fireEvent(document.body, new Event("beforepaste", { bubbles: true, cancelable: true })), "Safari: a page that wants it says so").toBe(false);
      paste(document.body);
      expect(pasted()).toBe(LONG);
      paste(app, "once");
      expect(pasted()).toBe(`${LONG}once`);
    });

    it("stays where he pastes it, in a field of this page or behind its menu", async () => {
      await begin();
      await choose("Keyboard");
      const field = screen.getByRole("textbox");
      paste(field);
      expect(fireEvent(field, new Event("beforepaste", { bubbles: true, cancelable: true }))).toBe(true);
      await press("Close the text field");
      await press("Menu");
      paste(document.body);
      expect(pasted()).toBe("");
    });

    it("is typed by the menu, for whoever has no such keys", async () => {
      const app = await begin();
      copied(async () => LONG);
      await choose("Paste");
      expect(pasted()).toBe(LONG);
      expect(app).toHaveFocus();
      expect(screen.queryByRole("textbox")).toBeNull();
    });

    it.each([
      ["the browser cannot", undefined],
      ["he has said no", () => Promise.reject(new DOMException("no", "NotAllowedError"))],
      ["it is a picture", async () => ""],
    ])("has a field to paste it into when %s", async (_, readText) => {
      await begin();
      copied(readText);
      await choose("Paste");
      const field = screen.getByRole("textbox");
      expect(field).toHaveFocus();
      expect(field).toHaveAttribute("placeholder", "Paste here");
      fireEvent.input(field, { target: { value: LONG } });
      expect(pasted()).toBe(LONG);
    });
  });

  it("his own keyboard, only when he asks for it", async () => {
    const app = await begin();
    expect(screen.queryByRole("textbox")).toBeNull();
    await choose("Keyboard");
    const field = screen.getByRole("textbox");
    expect(field).toHaveFocus();
    fireEvent.input(field, { target: { value: "é" } });
    expect(sent().at(-1)).toEqual({ t: "text", text: "é" });
    await press("Close the text field");
    expect(screen.queryByRole("textbox")).toBeNull();
    expect(app).toHaveFocus();
  });

  it("a letter that cannot reach the app: it says so once, and has the field that can", async () => {
    const app = await begin();
    const before = sent().length;
    fireEvent.keyDown(app, { key: "ü" });
    expect(sent().slice(before)).toEqual([{ t: "text", text: "ü" }]);
    expect(screen.queryByText(/does not reach the phone/)).toBeNull();
    fireEvent.keyDown(app, { key: "Process" });
    expect(sent()).toHaveLength(before + 1);
    expect(screen.getByText(/^This letter does not reach the phone from here/)).toBeVisible();
    await press("Use your own keyboard");
    expect(screen.getByRole("textbox")).toHaveFocus();
    expect(screen.queryByText(/does not reach the phone/)).toBeNull();
    await press("Close the text field");
    expect(screen.queryByText(/does not reach the phone/)).toBeNull();
  });

  it("the phone ends soon while he types: neither the message nor closing it takes his keyboard away", async () => {
    await begin();
    await choose("Keyboard");
    const field = screen.getByRole("textbox");
    say({ t: "warning", reason: "no_credit", seconds: 300 });
    expect(screen.getByText(/^This phone ends/)).toBeVisible();
    expect(field).toHaveFocus();
    const close = screen.getByRole("button", { name: "Close this message" });
    expect(fireEvent.mouseDown(close), "the press leaves the focus where it is").toBe(false);
    fireEvent.click(close);
    expect(screen.queryByText(/^This phone ends/)).toBeNull();
    expect(field).toHaveFocus();
  });

  it("the way back of an Android phone is the way back in the Android app, and does not leave the page", async () => {
    await begin({ platform: "android", device: "Android" });
    const menu = sheet();
    await back();
    await back();
    expect(sent().filter((m) => m.t === "button")).toHaveLength(2);
    await press("Menu");
    expect(screen.getByRole("button", { name: "Back" })).toBeVisible();
    await back();
    expect([menu.open, sent().filter((m) => m.t === "button").length]).toEqual([false, 2]);
    expect(full()).toBe("app");
  });

  it("an iPhone has no such way: the menu opens. While he waits it asks whether to stop", async () => {
    open(`#${REFERENCE}`);
    await press("Open");
    await back();
    expect(screen.getByRole("button", { name: "End it" })).toBeVisible();
    await back();
    expect(screen.queryByRole("button", { name: "End it" })).toBeNull();
    await picture();
    await back();
    expect(sheet().open).toBe(true);
    expect(sent()).not.toContainEqual({ t: "end" });
  });

  it("he turns his phone, and the simulated one turns once", async () => {
    let type = "portrait-primary";
    const turns = new EventTarget();
    Object.defineProperty(turns, "type", { get: () => type });
    vi.stubGlobal("screen", { orientation: turns });
    await begin();
    const turned = () => sent().filter((m) => m.t === "rotate");
    expect(turned()).toEqual([]);
    type = "landscape-primary";
    act(() => void turns.dispatchEvent(new Event("change")));
    expect(turned()).toEqual([{ t: "rotate", to: "landscape" }]);
    say({ t: "hello", width: 400, height: 200, codec: "jpeg", device: "iPhone" });
    act(() => void window.dispatchEvent(new Event("resize")));
    expect(turned()).toHaveLength(1);
    type = "portrait-primary";
    act(() => void turns.dispatchEvent(new Event("change")));
    expect(turned()).toHaveLength(2);
    say({ t: "hello", width: 200, height: 400, codec: "jpeg", device: "iPhone" });

    // There and back, before the phone has said that it has turned.
    for (type of ["landscape-primary", "portrait-primary"]) act(() => void turns.dispatchEvent(new Event("change")));
    expect(turned().slice(2)).toEqual([{ t: "rotate", to: "landscape" }, { t: "rotate", to: "portrait" }]);
  });

  const turned = () => sent().flatMap((m) => (m.t === "rotate" ? [m.to] : []));
  /** The relay answers the page all the while: its line does not break. */
  const passes = async (ms: number) => {
    for (let i = 0; i < ms; i += 100) {
      say({ t: "line" });
      await act(async () => void (await vi.advanceTimersByTimeAsync(100)));
    }
  };
  const shows = (wide: boolean) => say({ t: "hello", width: wide ? 400 : 200, height: wide ? 200 : 400, codec: "jpeg", platform: "android", device: "Android" });
  const android = async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    await begin({ platform: "android", device: "Android" });
    await act(async () => Socket.all[0]!.onopen!());
  };

  it("a turn that nothing on the phone has shown is taken back, so that the next app does not open lying on its side", async () => {
    await android();
    // Its home screen stays as it is.
    await choose("Turn");
    await passes(2_600);
    expect(screen.getAllByText("What is open now does not turn.")[0]).toBeInTheDocument();
    expect(turned(), "a slow one can still come").toEqual(["landscape"]);
    await passes(5_100);
    expect(turned()).toEqual(["landscape", "portrait"]);
    expect(screen.queryByText("What is open now does not turn.")).toBeNull();

    // An app turns, and then he leaves it for the home screen: the phone lies on its side, and he has seen that.
    await choose("Turn");
    shows(true);
    await passes(10_000);
    shows(false);
    await passes(10_000);
    expect(turned().slice(2)).toEqual(["landscape"]);
    await choose("Turn");
    await passes(10_000);
    expect(turned().slice(3), "it lies as before").toEqual(["landscape"]);
    shows(true);
    await choose("Turn");
    shows(false);
    await passes(10_000);
    expect(turned().slice(4)).toEqual(["portrait"]);
  });

  it("a game that is always wide does not lay the phone on its side when he turns that", async () => {
    await android();
    shows(true);
    await choose("Turn");
    await passes(10_000);
    expect(turned()).toEqual(["portrait"]);
  });

  /** His own phone, whose browser holds it as the page wants, but only on the whole screen. */
  const inHisHand = () => {
    let type = "portrait-primary";
    const orientation = new EventTarget();
    Object.defineProperty(orientation, "type", { get: () => type });
    const lies = (to: string) => {
      type = `${to}-primary`;
      act(() => void orientation.dispatchEvent(new Event("change")));
    };
    const lock = vi.fn(async (to: string) => {
      if (!whole) throw new Error("not on the whole screen");
      lies(to);
    });
    vi.stubGlobal("screen", { orientation: Object.assign(orientation, { lock }) });
    return { lock, lies };
  };

  it("on the whole screen his own phone comes back with it, each time", async () => {
    const { lock } = inHisHand();
    await android();
    for (let i = 1; i < 3; i++) {
      await choose("Turn");
      await passes(10_000);
      expect(lock.mock.calls.flat().slice(-2)).toEqual(["landscape", "portrait"]);
      expect(turned().at(-1), "and so does the simulated one").toBe("portrait");
      expect(turned().filter((to) => to === "landscape")).toHaveLength(i);
    }
  });

  it("his own hand counts more: what he has laid on its side himself stays so", async () => {
    const { lies } = inHisHand();
    ask.mockReset(); // no whole screen
    await android();
    await choose("Turn");
    await passes(1_000);
    lies("landscape");
    await passes(10_000);
    expect(turned().at(-1)).toBe("landscape");
  });

  it("while the phone cannot be reached he is told, can end it, and nothing that he does gets lost", async () => {
    let type = "portrait-primary";
    const turns = new EventTarget();
    Object.defineProperty(turns, "type", { get: () => type });
    vi.stubGlobal("screen", { orientation: turns });
    const app = await begin({ platform: "android", device: "Android" });
    await choose("Keyboard");
    const field = screen.getByRole("textbox");
    fireEvent.input(field, { target: { value: "half" } });
    const was = sent().length;

    say({ t: "state", state: "away" });
    expect(screen.getAllByText(/^The Mac that has this phone has lost its connection\./), "over the picture, and for a screen reader").toHaveLength(2);
    expect(field, "and what is in it stays").toHaveValue("half");
    expect(field).toHaveAttribute("readonly");
    expect(field).toHaveAccessibleDescription("You can type again when the phone is back.");
    fireEvent.keyDown(field, { key: "Enter" });
    fireEvent.keyDown(app, { key: "a" });
    fireEvent.paste(app, { clipboardData: { getData: () => "from elsewhere" } });
    for (const name of ["Back", "Turn", "Paste", "Restart app", "Open link", "Open the link", "Delete", "Enter"]) expect(screen.getByRole("button", { name, hidden: true })).toBeDisabled();
    type = "landscape-primary";
    act(() => void turns.dispatchEvent(new Event("change")));
    expect([sent().length, (field as HTMLInputElement).value]).toEqual([was, "half"]);
    await press("End it");
    expect(screen.getByRole("heading", { name: "End the demo?" })).toBeVisible();
    await press("Keep going");

    say({ t: "state", state: "running" });
    expect(screen.queryByText(/lost its connection/)).toBeNull();
    expect(sent().slice(was), "his phone was turned meanwhile").toEqual([{ t: "rotate", to: "landscape" }]);
    expect(field).not.toHaveAttribute("readonly");
    fireEvent.input(field, { target: { value: "half." } });
    expect(sent().at(-1)).toEqual({ t: "text", text: "." });

    // And he turns the simulated one alone: a line that breaks after that turns nothing back.
    await press("Menu");
    await press("Turn");
    const now = sent().length;
    say({ t: "state", state: "reconnecting" });
    say({ t: "state", state: "running" });
    expect(sent()).toHaveLength(now);
  });

  it("no clock: a phone has no time that runs out", async () => {
    vi.useFakeTimers({ toFake: ["setInterval", "clearInterval", "Date"] });
    await begin();
    act(() => void vi.advanceTimersByTime(5 * 60 * 60_000));
    expect(buttons()).toEqual(["Menu"]);
    expect(within(sheet()).queryByRole("timer", { hidden: true })).toBeNull();
    vi.useRealTimers();
  });

  it("nobody touches it: it says so over the picture, and one tap keeps it", async () => {
    const app = await begin();
    say({ t: "warning", reason: "idle", seconds: 30 });
    await press("I am still here");
    expect(sent().at(-1)).toEqual({ t: "stay" });
    expect(app).toHaveFocus();
    say({ t: "demo", ...demo, state: "ended", reason: "idle", idle_seconds: 300 });
    expect(screen.getByText(/nobody touched it for 5 minutes/)).toBeVisible();
    expect([full(), leave.mock.calls.length], "the website is back").toEqual([undefined, 1]);
    // Another start is a tap too.
    answer = () => json(201, { ...started, id: "d2" });
    await press("Start again");
    expect([full(), ask.mock.calls.length]).toEqual(["wait", 2]);
  });

  it("an app that has stopped says how it starts again", async () => {
    await begin();
    say({ t: "state", state: "app_stopped" });
    await press("Start the app again");
    expect(sent().at(-1)).toEqual({ t: "restart" });
  });

  it("two fingers are two fingers, wherever they are on the screen", async () => {
    const app = await begin();
    const surface = app.closest("[data-glass]")!;
    Object.assign(surface, { setPointerCapture() {} });
    const down = (pointerId: number, clientX: number, clientY: number) =>
      fireEvent(surface, Object.assign(new MouseEvent("pointerdown", { bubbles: true, cancelable: true, clientX, clientY }), { pointerId }));
    down(1, 50, 100);
    down(2, 150, 300);
    expect(touches()).toEqual(["down 0.25 0.25", "down 0.75 0.75"]);
    const touch = new Event("touchstart", { bubbles: true, cancelable: true });
    app.dispatchEvent(touch);
    expect(touch.defaultPrevented, "no zoom, no loading anew, no menu of the browser").toBe(true);
  });

  it("the menu button goes where it is pulled, and that is no press", async () => {
    await begin();
    const dot = screen.getByRole("button", { name: "Menu" });
    Object.assign(dot, { setPointerCapture() {} });
    const pointer = (type: string, clientX: number, clientY: number) => fireEvent(dot, new MouseEvent(type, { bubbles: true, clientX, clientY }));
    const menu = sheet();
    const rest = dot.style.left;
    pointer("pointerdown", 900, 700);
    pointer("pointermove", 903, 702); // a finger is never quite still
    pointer("pointerup", 903, 702);
    fireEvent.click(dot);
    expect([menu.open, dot.style.left]).toEqual([true, rest]);
    menu.close();
    pointer("pointerdown", 900, 700);
    pointer("pointermove", 100, 300);
    expect([dot.style.left, dot.style.top]).toEqual(["100px", "300px"]);
    pointer("pointerup", 100, 300);
    fireEvent.click(dot);
    expect([menu.open, dot.style.left, dot.style.top]).toEqual([false, "20px", "300px"]);
    await choose("Move button");
    expect(dot.style.left).toBe(`${window.innerWidth - 20}px`);
  });
});

describe("a phone that was away", () => {
  const kept = () => localStorage.getItem("iogrid-demo");
  const thrownAway = () => {
    cleanup();
    sessionStorage.clear();
  };

  it("finds its demo again when the browser had to close, with the link or without it", async () => {
    isPhone();
    open(`#${REFERENCE}`);
    await press("Open");
    for (const hash of ["", `#${REFERENCE}`]) {
      thrownAway();
      open(hash);
      Socket.all.at(-1)!.onopen!();
      expect(Socket.all.at(-1)!.sent).toEqual([{ t: "view", key: started.viewer_key }, itsZone]);
    }
    expect(fetched).toHaveBeenCalledOnce();
    // Another link is another app, and the demo of the first tab stays where it is.
    thrownAway();
    open(`#${"o".repeat(43)}`);
    expect(screen.getByRole("button", { name: "Open" })).toBeEnabled();
    expect(kept()).toContain(started.viewer_key);
    // It is forgotten with the end of the demo.
    thrownAway();
    open("");
    say({ t: "demo", ...demo, state: "ended", reason: "left" });
    expect(screen.getByRole("heading", { name: "The demo has ended." })).toBeVisible();
    expect(kept()).toBeNull();
  });

  it("finds a phone that goes on after days, until our service says that it is over", async () => {
    isPhone();
    open(`#${REFERENCE}`);
    await press("Open");
    thrownAway();
    vi.useFakeTimers({ now: Date.now() + 3 * 24 * 60 * 60_000 });
    open("");
    expect(Socket.all).toHaveLength(2);
    act(() => Socket.all.at(-1)!.onclose!({ code: 4401 })); // it knows no such demo any more
    expect(screen.getByRole("button", { name: "Open" })).toBeEnabled();
    expect(kept()).toBeNull();
  });

  it("knows the one that an older version of this page has kept", async () => {
    isPhone();
    localStorage.setItem("iogrid-demo", JSON.stringify({ reference: REFERENCE, id: "d9", key: "k9", at: Date.now() }));
    open("");
    Socket.all.at(-1)!.onopen!();
    expect(Socket.all.at(-1)!.sent).toEqual([{ t: "view", key: "k9" }, itsZone]);
  });

  it("has two links: each finds its own phone, and without a link comes the newest", async () => {
    isPhone();
    const [other, mine] = ["o".repeat(43), started.viewer_key];
    localStorage.setItem("iogrid-demo", JSON.stringify([{ reference: other, id: "d9", key: "k9" }]));
    open(`#${REFERENCE}`);
    await press("Open");
    for (const [hash, key] of [["", mine], [`#${other}`, "k9"], ["", "k9"], [`#${REFERENCE}`, mine]] as const) {
      thrownAway();
      open(hash);
      Socket.all.at(-1)!.onopen!();
      expect(Socket.all.at(-1)!.sent).toEqual([{ t: "view", key }, itsZone]);
    }
    say({ t: "demo", ...demo, state: "ended", reason: "ended_by_visitor" });
    expect(kept(), "the other one goes on").toContain("k9");
    expect(kept()).not.toContain(mine);
  });

  it("a computer can belong to several people: there he comes back with the link, and with nothing else", async () => {
    open(`#${REFERENCE}`);
    await press("Open");
    thrownAway();
    open("");
    expect(screen.getByRole("heading", { name: "This link is incomplete." })).toBeVisible();
    expect(document.body).not.toHaveTextContent("Shop");
    thrownAway();
    open(`#${REFERENCE}`);
    Socket.all.at(-1)!.onopen!();
    expect(Socket.all.at(-1)!.sent).toEqual([{ t: "view", key: started.viewer_key }, itsZone]);
    expect(fetched).toHaveBeenCalledOnce();
  });

  it("says that he is here, as soon as he looks at the page again", async () => {
    open(`#${REFERENCE}`);
    await press("Open");
    await picture();
    const sent = () => Socket.all.at(-1)!.sent;
    await visible(false);
    expect(sent()).toEqual([]);
    await visible(true);
    expect(sent()).toEqual([{ t: "stay" }]);
    // The line had broken meanwhile: the next one says it.
    vi.useFakeTimers();
    act(() => Socket.all.at(-1)!.onclose!({ code: 1006 }));
    await visible(false);
    await visible(true);
    expect(Socket.all).toHaveLength(2);
    Socket.all[1]!.onopen!();
    Socket.all[1]!.sent = [];
    say({ t: "demo", ...demo, state: "running" });
    expect(sent()).toEqual([{ t: "stay" }]);
    // A line that breaks later is no sign of him.
    vi.advanceTimersByTime(31_000);
    act(() => Socket.all[1]!.onclose!({ code: 1006 }));
    await act(async () => void (await vi.advanceTimersByTimeAsync(1000)));
    say({ t: "demo", ...demo, state: "running" });
    expect([Socket.all.length, sent()]).toEqual([3, []]);
  });
});

describe("a demo", () => {
  beforeEach(async () => {
    open(`#${REFERENCE}`);
    await press("Open");
  });

  it("says what happens while the machine starts", () => {
    say({ t: "demo", ...demo, state: "starting", start_up_to_seconds: 240 });
    say({ t: "state", state: "installing" });
    expect(screen.getByRole("status")).toHaveTextContent("The app is being installed.");
    expect(screen.queryByText(/4 minutes/), "the bar says it better").toBeNull();
    expect(screen.queryByRole("timer"), "no clock counts up").toBeNull();
  });

  /** The bar as a screen reader has it, and the step that is marked. */
  const bar = () => {
    const at = screen.getByRole("progressbar", { name: "Start of the demo" });
    const step = screen.queryAllByRole("listitem").filter((li) => li.getAttribute("aria-current") === "step");
    return [at.getAttribute("aria-valuenow"), at.getAttribute("aria-valuetext"), ...step.map((li) => li.textContent)];
  };
  const pass = (seconds: number) => act(() => void vi.advanceTimersByTime(seconds * 1000));

  it("has a bar with the step and the time that is left, and says it when that takes longer", async () => {
    vi.useFakeTimers();
    say({ t: "demo", ...demo });
    expect(bar(), "nobody knows how long the line takes").toEqual([null, "In line. The bar starts when a machine is working for you.", "In line"]);
    pass(600);
    expect(bar()[0]).toBeNull();
    say({ t: "demo", ...demo, state: "starting" });
    expect(bar()).toEqual(["0", "Fresh machine. About 90 seconds left.", "Fresh machine"]);
    pass(20);
    expect(bar()).toEqual(["19", "Fresh machine. About 90 seconds left.", "Fresh machine"]);
    say({ t: "state", state: "booting" });
    expect(bar()).toEqual(["34", "Phone starts. About 1 minute left.", "Phone starts"]);
    expect(screen.getAllByRole("listitem").map((li) => li.textContent)).toEqual(["In line: done", "Fresh machine: done", "Phone starts", "App installs", "App opens"]);
    expect(screen.getByRole("status")).toHaveTextContent(/^The simulated iPhone is starting up\.$/);
    pass(80);
    expect(bar()[1]).toBe("Phone starts. This takes longer than usual.");
    expect(screen.getByText(/If it does not start, this page tells you\./)).toBeVisible();
    expect(screen.getByRole("status")).toHaveTextContent(/^The simulated iPhone is starting up\. This takes longer than usual\.$/);
    expect(Number(bar()[0])).toBeLessThan(95);
    say({ t: "state", state: "launching" });
    expect(bar()).toEqual(["95", "App opens. Almost there.", "App opens"]);
    say({ t: "state", state: "running" });
    pass(1);
    expect(bar()[2]).toBe("App opens");
    vi.useRealTimers();
    await picture();
    expect(screen.queryByRole("progressbar")).toBeNull();
  });

  it("the bar goes on where it was after a reload, and begins anew with another demo", async () => {
    vi.useFakeTimers();
    say({ t: "demo", ...demo, platform: "android", state: "starting" });
    pass(12);
    say({ t: "state", state: "booting" });
    pass(7);
    const before = bar();
    expect(before).toEqual(["62", "Phone starts. About 20 seconds left.", "Phone starts"]);
    cleanup();
    open("");
    expect(Socket.all).toHaveLength(2);
    expect(bar(), "before anybody has said a word").toEqual(before);
    say({ t: "demo", ...demo, platform: "android", state: "starting" });
    say({ t: "state", state: "booting" });
    expect(bar()).toEqual(before);
    say({ t: "demo", ...demo, state: "ended", reason: "device_lost" });
    vi.useRealTimers();
    await press("Start again");
    expect(bar()[0]).toBeNull();
    expect(screen.getByText("In line")).toBeVisible();
    say({ t: "demo", ...demo, state: "starting" });
    expect(bar()[0]).toBe("0");
  });

  it("an app that runs since long is not late when the page is loaded again", async () => {
    vi.useFakeTimers();
    const late = () => screen.queryAllByText(/takes longer than usual/).length > 0;
    say({ t: "demo", ...demo, state: "starting" });
    say({ t: "state", state: "running" });
    pass(1200);
    cleanup();
    open("");
    expect(late(), "nobody has said yet how it stands").toBe(false);
    say({ t: "demo", ...demo, state: "running" });
    expect(late()).toBe(false);
    say({ t: "demo", ...demo, state: "starting" });
    expect(late(), "now it is").toBe(true);
  });

  it("says how many others are before him, and shows no work where there is none", () => {
    say({ t: "demo", ...demo, place: 1, machine: true, builds_before: 3 });
    expect(screen.getByRole("status")).toHaveTextContent("3 others are before you.");
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Waiting to start Shop");
    expect(document.title).toBe("Waiting for a free machine — iogrid");
    expect(bar()[0]).toBeNull();
    say({ t: "demo", ...demo, place: 1, machine: true, builds_before: 0 });
    expect(screen.getByRole("status")).toHaveTextContent("It is your turn. We are waiting for a free machine.");
    say({ t: "demo", ...demo, state: "starting" });
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Shop is starting");
    expect(document.title).toBe("Your demo is starting — iogrid");
    expect(bar()[0]).toBe("0");
  });

  it("an Android phone has its button to go back, and says what it lacks", async () => {
    say({ t: "demo", ...demo, platform: "android", state: "starting" });
    say({ t: "state", state: "booting" });
    expect(screen.getByRole("status")).toHaveTextContent("The simulated Android phone is starting up.");
    const canvas = await picture({ platform: "android" });
    await press("More");
    expect(screen.getByText(/has no Google services/).closest("dialog")).toHaveAttribute("open");
    await press("Back");
    expect(Socket.all[0]!.sent.at(-1)).toEqual({ t: "button", name: "back" });
    expect(canvas, "the keyboard is the app's again").toHaveFocus();
    expect(document.body).not.toHaveTextContent("iPhone");
  });

  it.each([{}, { platform: "ios" }])("an iPhone has no such button: %j", async (more) => {
    await picture(more);
    expect(screen.getByRole("button", { name: "Turn" })).toBeVisible();
    expect(screen.queryByRole("button", { name: "Back" })).toBeNull();
    expect(screen.queryByText(/Google/)).toBeNull();
  });

  it("only the device says which phone it is", async () => {
    await picture();
    say({ t: "demo", ...demo, platform: "android", state: "running" });
    expect(screen.queryByRole("button", { name: "Back" })).toBeNull();
  });

  it("the warning has a button that keeps it", async () => {
    say({ t: "demo", ...demo, state: "running" });
    say({ t: "warning", reason: "idle", seconds: 30 });
    expect(screen.getByRole("alert")).toHaveTextContent("The demo ends in 30 seconds.");
    await press("I am still here");
    expect(Socket.all[0]!.sent.at(-1)).toEqual({ t: "stay" });
    say({ t: "warning", reason: "none", seconds: 0 });
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("what is lost is kept for as long as the server says", () => {
    say({ t: "demo", ...demo, away_seconds: 300 });
    lose();
    lose();
    expect(screen.getByText("The connection was lost. We are trying again. We will keep your place for 5 minutes.")).toBeVisible();
    say({ t: "demo", ...demo, state: "starting", away_seconds: 120 });
    lose();
    lose();
    expect(screen.getByText("The connection was lost. We are trying again. We will keep your app for 2 minutes.")).toBeVisible();
  });

  it.each([
    ["the menu", "More", "Two fingers"],
    ["the question before the end", "", "End it"],
  ])("a warning does not lie behind %s", async (_, first, inside) => {
    await picture();
    if (first) await press(first);
    else await choose("End the demo");
    expect(screen.getByRole("button", { name: inside })).toBeVisible();
    say({ t: "warning", reason: "idle", seconds: 30 });
    expect(screen.queryByRole("button", { name: inside })).toBeNull();
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(screen.getByRole("button", { name: "I am still here" })).toBeVisible();
    // He may still open it while that is there.
    await press("More");
    expect(screen.getByRole("button", { name: "Two fingers" })).toBeVisible();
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

    await choose("Tap with keys");
    expect(canvas).toHaveFocus();
    expect(screen.getByText(/You are tapping with keys/)).toHaveAttribute("role", "status");
    expect(canvas).toHaveAccessibleDescription(/arrow keys move the point\. Enter taps.*Shift and an arrow key swipe/);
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

    // The point moves: no touch, but he is there. It is said once in 10 seconds.
    vi.useFakeTimers({ now: Date.now() });
    const said = () => Socket.all[0]!.sent.filter((m) => m.t === "stay").length;
    for (let i = 0; i < 5; i++) fireEvent.keyDown(canvas, { key: "ArrowUp" });
    expect(said()).toBe(1);
    vi.advanceTimersByTime(10_000);
    fireEvent.keyDown(canvas, { key: "ArrowUp" });
    expect(said()).toBe(2);
    vi.useRealTimers();
    // With two fingers there are two points.
    await choose("Two fingers");
    expect(canvas.parentElement!.querySelectorAll("span")).toHaveLength(2);
    await choose("Two fingers");
    expect(canvas.parentElement!.querySelectorAll("span")).toHaveLength(1);

    await choose("Tap with keys");
    expect(screen.queryByText(/You are tapping with keys/)).toBeNull();
    fireEvent.keyDown(canvas, { key: "ArrowUp" });
    expect(sent()).toEqual({ t: "key", key: "arrow-up" });
  });

  it("the question before the end stays when the picture comes, and leaves the keyboard on it", async () => {
    await press("Stop waiting");
    const goOn = screen.getByRole("button", { name: "Keep going" });
    goOn.focus();
    const canvas = await picture();
    expect(goOn).toHaveFocus();
    expect(goOn.closest("dialog")).toHaveAttribute("open");
    await press("Keep going");
    expect(canvas).toHaveFocus();
  });

  it("whatever he chose in the menu, his next key is for the app. Only a menu he closes leaves him on its button", async () => {
    const canvas = await picture({ platform: "android" });
    const dot = screen.getByRole("button", { name: "More" });
    // A browser gives the focus back to the button that opened the dialog.
    vi.spyOn(HTMLDialogElement.prototype, "close").mockImplementation(function (this: HTMLDialogElement) {
      this.open = false;
      dot.focus();
      this.dispatchEvent(new Event("close"));
    });
    for (const name of ["Back", "Turn", "Restart app", "Two fingers", "Tap with keys"]) {
      await choose(name);
      expect(canvas, name).toHaveFocus();
    }
    await choose("Close the menu");
    expect(dot).toHaveFocus();
    await choose("End the demo");
    await press("Keep going");
    expect(canvas, "after the question").toHaveFocus();
    await choose("End the demo");
    act(() => screen.getByRole<HTMLDialogElement>("dialog", { name: "End the demo?" }).close());
    expect(dot, "Escape").toHaveFocus();
  });

  describe("ends soon, and nothing that he does in the app moves that", () => {
    beforeEach(() => void vi.useFakeTimers({ toFake: ["setInterval", "clearInterval", "Date"] }));
    const pass = (seconds: number) => act(async () => void (await vi.advanceTimersByTimeAsync(seconds * 1000)));
    const warn = (reason: string, seconds = 0) => say({ t: "warning", reason, seconds });
    const line = () => screen.queryByText(/^This phone ends/);
    const NO_CREDIT = ": the credit behind this link is used up.";

    it("no credit: a line says when and why, counts down, and goes when there is credit again", async () => {
      await picture();
      // It is there before it speaks, or a screen reader says nothing.
      const place = screen.getAllByRole("status").find((s) => s.id === "" && s.childNodes.length === 0)!;
      warn("no_credit", 300);
      expect(place).toHaveTextContent(`This phone ends in about 5 minutes${NO_CREDIT}`);
      expect(screen.queryByRole("button", { name: "I am still here" }), "that would not help").toBeNull();
      expect(within(place).getByRole("timer"), "not read out each minute").toHaveTextContent(/^in about 5 minutes$/);
      await pass(180);
      expect(place).toHaveTextContent(`This phone ends in about 2 minutes${NO_CREDIT}`);
      await pass(40);
      expect(place).toHaveTextContent(`This phone ends in about 1 minute${NO_CREDIT}`);
      const before = line()!.firstChild;
      await pass(21);
      expect(place).toHaveTextContent(`This phone ends in less than a minute${NO_CREDIT}`);
      expect(place.firstChild, "new text, so it is read out once more").not.toBe(before);
      warn("none");
      expect(place).toBeEmptyDOMElement();
    });

    it.each([
      ["time_over", "This phone ends in less than a minute: the time that was set for it is nearly up."],
      ["a_new_word", "This phone ends in less than a minute."],
    ])("%s", async (reason, words) => {
      await picture();
      warn(reason, 60);
      expect(line()).toHaveTextContent(words);
    });

    it("the computer has to go: to the second, and he can start a new one", async () => {
      const WHY = ": the computer that it runs on gets an update, or its owner needs it. Then you can start a new one.";
      await picture();
      warn("moving", 70);
      expect(line()).toHaveTextContent(`This phone ends in 1:10 minutes${WHY}`);
      await pass(25);
      expect(line()).toHaveTextContent(`This phone ends in 45 seconds${WHY}`);
      say({ t: "demo", ...demo, state: "ended", reason: "moving" });
      expect(screen.getByRole("heading", { name: "This phone is gone." })).toBeVisible();
      expect(screen.getByText(/What you did on the phone is deleted with it\. Start again, and you get a new one on another computer\.$/)).toBeVisible();
      expect(screen.getByRole("button", { name: "Start again" })).toBeEnabled();
    });

    it("closed, it comes back once: in the last minute", async () => {
      const canvas = await picture();
      warn("no_credit", 300);
      await press("Close this message");
      expect(line()).toBeNull();
      expect(canvas, "his next key is for the app").toHaveFocus();
      await pass(239);
      expect(line()).toBeNull();
      await pass(2);
      expect(line()).toHaveTextContent("in less than a minute");
      await press("Close this message");
      await pass(58);
      expect(line()).toBeNull();
    });

    it("the same end told once more is no news, and a much later one is", async () => {
      await picture();
      warn("no_credit", 300);
      await press("Close this message");
      lose();
      lose();
      say({ t: "demo", ...demo, state: "running" });
      await pass(10);
      warn("no_credit", 295); // the balance is counted anew, and the end moves a little
      expect(line()).toBeNull();
      warn("none");
      await pass(100);
      warn("no_credit", 300);
      expect(line()).toHaveTextContent("in about 5 minutes");
    });

    it("without a line to the phone it says nothing that nobody knows", async () => {
      await picture();
      warn("no_credit", 300);
      lose();
      lose();
      expect(line()).toBeNull();
    });

    it("leaves him where he is: at the menu, and at the question", async () => {
      await picture();
      await press("More");
      warn("no_credit", 300);
      expect(screen.getByRole("button", { name: "Two fingers" }).closest("dialog")).toHaveAttribute("open");
      await press("End the demo");
      warn("time_over", 60);
      expect(screen.getByRole("button", { name: "End it" }).closest("dialog")).toHaveAttribute("open");
    });

    it("nobody touches it either: that has its button, and the line comes back after it", async () => {
      await picture();
      warn("no_credit", 300);
      warn("idle", 30);
      expect(line()).toBeNull();
      await press("I am still here");
      warn("no_credit", 290);
      expect(line()).toHaveTextContent("in about 5 minutes");
      expect(screen.queryByRole("alert")).toBeNull();
    });

    it("the end without credit says why, and offers no start that ends at once", async () => {
      await picture();
      warn("no_credit", 60);
      say({ t: "demo", ...demo, state: "ended", reason: "no_credit" });
      expect(screen.getByRole("heading", { name: "This phone is not paid for any more." })).toBeVisible();
      expect(screen.getByText("The app's maker pays for the phone, and there is no credit for it at the moment. Please tell the person who gave you the link.")).toBeVisible();
      expect(line()).toBeNull();
      expect(screen.queryByRole("button", { name: "Start again" })).toBeNull();
    });

    it("the time that was set for it is another matter: he may begin again", async () => {
      await picture();
      say({ t: "demo", ...demo, state: "ended", reason: "time_over" });
      expect(screen.getByRole("button", { name: "Start again" })).toBeVisible();
    });
  });

  it("ends when the server says so", async () => {
    say({ t: "demo", ...demo });
    await press("Stop waiting");
    await press("End it");
    expect(Socket.all[0]!.sent.at(-1)).toEqual({ t: "end" });
    say({ t: "demo", ...demo, state: "ended", reason: "ended_by_visitor" });
    expect(screen.getByText("The machine is being deleted, along with everything you typed.")).toBeVisible();
  });

  it("says it again in each new connection, and that it is over when it is", async () => {
    vi.useFakeTimers();
    const wait = (ms: number) => act(async () => void (await vi.advanceTimersByTimeAsync(ms)));
    act(() => Socket.all[0]!.onclose!({ code: 1006 }));
    await press("Stop waiting");
    await press("End it");
    for (const n of [1, 2]) {
      await wait(1000);
      expect(Socket.all).toHaveLength(n + 1);
      expect(Socket.all[n]!.sent).toEqual([]);
      say({ t: "demo", ...demo });
      expect(Socket.all[n]!.sent).toEqual([{ t: "end" }]);
      await wait(5_000); // the service hears it, and reaches neither the machine nor whoever keeps the demos
      expect(screen.queryByRole("heading", { name: "You have ended the demo." })).toBeNull();
      expect(screen.getAllByText(VISITOR.ending.noMac)).toHaveLength(2);
      if (n === 1) act(() => Socket.all[1]!.onclose!({ code: 1012 })); // another pod has it now
    }
    say({ t: "demo", ...demo, state: "ended", reason: "ended_by_visitor" });
    expect(screen.getByRole("heading", { name: "You have ended the demo." })).toBeVisible();
    expect(sessionStorage.getItem("iogrid-demo"), "the next demo does not end by itself").not.toContain("ending");
  });

  it("an end that nobody has heard goes on when the page is loaded again, and in a phone's next tab", async () => {
    isPhone();
    cleanup();
    open("");
    await press("Stop waiting");
    await press("End it");
    expect(screen.getAllByText(VISITOR.ending.now)).toHaveLength(2);
    expect(document.title).toMatch(/^Ending the demo/);
    for (const reload of [() => {}, () => sessionStorage.clear()]) {
      cleanup();
      reload();
      open("");
      say({ t: "demo", ...demo, state: "running" });
      expect(Socket.all.at(-1)!.sent).toEqual([{ t: "end" }]);
      expect(screen.getAllByText(VISITOR.ending.now)).toHaveLength(2);
    }
    say({ t: "demo", ...demo, state: "ended", reason: "ended_by_visitor" });
    expect(localStorage.getItem("iogrid-demo")).toBeNull();
  });

  it("an end that nobody can hear yet is no end, however long that takes", async () => {
    vi.useFakeTimers();
    act(() => Socket.all[0]!.onclose!({ code: 1006 }));
    await press("Stop waiting");
    await press("End it");
    await act(async () => void (await vi.advanceTimersByTimeAsync(2900)));
    expect(screen.getAllByText(VISITOR.ending.now), "that is no long time yet").toHaveLength(2);
    await act(async () => void (await vi.advanceTimersByTimeAsync(200)));
    expect(screen.getAllByText(VISITOR.ending.noService)).toHaveLength(2);
    for (let i = 0; i < 6; i++) {
      await act(async () => {
        await vi.advanceTimersByTimeAsync(10_000);
        if (Socket.all.at(-1)!.onclose) Socket.all.at(-1)!.onclose!({ code: 1006 });
      });
    }
    expect(screen.queryByRole("heading", { name: "You have ended the demo." })).toBeNull();
    expect(sessionStorage.getItem("iogrid-demo"), "after a reload he can still end it").toContain('"key"');
    await act(async () => void (await vi.advanceTimersByTimeAsync(10_000)));
    say({ t: "demo", ...demo });
    expect(Socket.all.at(-1)!.sent).toEqual([{ t: "end" }]);
    expect(screen.queryByText(/has not ended yet/)).toBeNull();
    say({ t: "demo", ...demo, state: "ended", reason: "ended_by_visitor" });
    expect(screen.getByText("The machine is being deleted, along with everything you typed.")).toBeVisible();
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

describe("the direct way", () => {
  const apart = () => screen.getByRole("checkbox", { name: "Send everything through iogrid instead" });
  /** The numbers of the tries that the page has begun in this connection. */
  const tries = () => Socket.all.at(-1)!.sent.flatMap((m) => (m.t === "direct" ? [m.try] : []));
  const allowed = async () => {
    await picture();
    say({ t: "ways", direct: true, stun: [] });
  };
  const follow = (reference: string) =>
    act(() => {
      window.history.replaceState(null, "", `/demo#${reference}`);
      window.dispatchEvent(new HashChangeEvent("hashchange"));
    });
  beforeEach(() => vi.stubGlobal("RTCPeerConnection", class {}));

  it("is said before the start, tried beside the relay, and shown only when it is there", async () => {
    open(`#${REFERENCE}`);
    expect(screen.getByText(/The machine, and with it the app, can then see your internet address \(IP address\)\./)).toBeVisible();
    expect(apart()).not.toBeChecked();
    await press("Open");
    await allowed();
    expect(tries()).toEqual([1]);
    expect(screen.getByText("Connection:").parentElement, "and no clock").toHaveTextContent(/^Connection: through iogrid$/);
    // The next connection is a new one for the relay, and nobody has allowed it there yet.
    lose();
    say({ t: "ways", direct: true, stun: [] });
    expect(tries()).toEqual([]);
    vi.useFakeTimers({ toFake: ["Date"], now: Date.now() + 60_000 }); // the first one had come to nothing
    await allowed();
    expect(tries()).toEqual([2]);
  });

  it("is never tried for whoever does not want it: after a reload, after the end and with another link", async () => {
    open(`#${REFERENCE}`);
    fireEvent.click(apart());
    await press("Open");
    await allowed();
    expect(tries()).toEqual([]);

    cleanup();
    open("");
    await allowed();
    expect(tries()).toEqual([]);

    say({ t: "demo", ...demo, state: "ended", reason: "left" });
    await press("Start again");
    await allowed();
    expect([Socket.all.length, tries()]).toEqual([3, []]);

    follow("o".repeat(43));
    expect(apart()).toBeChecked();
    fireEvent.click(apart());
    cleanup();
    open("");
    expect(apart()).not.toBeChecked();
  });

  it("what he has chosen in this tab counts, also for a demo that the phone finds again", async () => {
    isPhone();
    open(`#${REFERENCE}`);
    await press("Open");
    cleanup();
    sessionStorage.clear();
    open(`#${"o".repeat(43)}`);
    await press("How this works");
    fireEvent.click(apart());
    follow(REFERENCE);
    await allowed();
    expect([fetched.mock.calls.length, tries()]).toEqual([1, []]);
  });
});

describe("an app that starts again", () => {
  const OPENS = "The app is opening.";
  const STOPPED = "The app has stopped. Press “Start the app again”.";
  const LOST = "No connection. The demo goes on, and we are trying again.";
  const is = (state: string) => say({ t: "state", state });
  /** What lies on top of the page, and what a screen reader says. */
  const says = () => [
    [...document.querySelectorAll(".pointer-events-none > p")].map((p) => p.firstChild!.textContent), // without its button
    screen.getAllByRole("status")[0]!.textContent,
  ];
  const nothing = [[], "Shop is running."];
  const both = (words: string) => [[words], words];
  let canvas: HTMLElement;
  beforeEach(async () => {
    open(`#${REFERENCE}`);
    await press("Open");
    canvas = await picture();
    is("running");
    expect(says()).toEqual(nothing);
  });

  it.each([
    ["it is there", ["launching", "running"]],
    ["it does not start", ["launching", "app_stopped"]],
    ["it shows up late, by itself", ["launching", "app_stopped", "running"]],
    ["he presses twice", ["launching", "launching", "running"]],
    ["it stops at once, and he tries again", ["launching", "running", "app_stopped", "launching", "running"]],
  ])("each state has its words, until the next one: %s", (_, states) => {
    for (const state of states) {
      is(state);
      expect(says(), state).toEqual(state === "launching" ? both(OPENS) : state === "app_stopped" ? both(STOPPED) : nothing);
    }
  });

  it("without a line it says only that, and then what the server says", async () => {
    is("launching");
    lose();
    expect(says(), "a short break").toEqual(both(OPENS));
    lose();
    await waitFor(() => expect(says()).toEqual([[LOST], LOST]));
    const back = (state: string) => {
      say({ t: "demo", ...demo, state: "running" });
      is(state);
    };
    back("launching");
    expect(says(), "it still opens").toEqual(both(OPENS));
    lose();
    lose();
    back("running");
    expect(says(), "it was there before the line was").toEqual(nothing);
  });

  it("no finger of the old picture lands in the new one", async () => {
    const finger = (what: string) => fireEvent(canvas, new MouseEvent(`pointer${what}`, { button: 0, clientX: 50, clientY: 100, bubbles: true }));
    const tap = ["down 0.25 0.25", "up 0.25 0.25"];
    finger("down");
    is("launching");
    expect(touches(), "the one that was down goes up").toEqual(tap);
    finger("up");
    finger("down");
    finger("up");
    finger("down");
    is("running");
    finger("up");
    expect(touches(), "nothing goes down, also not for the app that is there now").toEqual(tap);
    finger("down");
    finger("up");
    expect(touches(), "the next one is one again").toEqual([...tap, ...tap]);
  });

  it("while the machine's own line is away he reads that, and no touch gets lost without a word", () => {
    const finger = (what: string) => fireEvent(canvas, new MouseEvent(`pointer${what}`, { button: 0, clientX: 50, clientY: 100, bubbles: true }));
    is("reconnecting");
    expect(says()).toEqual(both(expect.stringMatching(/^We are restoring the connection to the phone\. It keeps running/)));
    finger("down");
    finger("up");
    expect(touches()).toEqual([]);
    is("running");
    expect(says()).toEqual(nothing);
    finger("down");
    finger("up");
    expect(touches()).toHaveLength(2);
  });

  it("when that takes long he reads why, without a clock, and may end it", async () => {
    const sent = () => Socket.all.at(-1)!.sent;
    await choose("Keyboard");
    is("reconnecting");
    expect(screen.queryByRole("button", { name: "End it" }), "a moment is no reason to end it").toBeNull();
    const was = sent().length;
    is("away");
    const words = screen.getAllByRole("status")[0]!.textContent!;
    expect(words).toMatch(/has lost its connection\. The phone goes on by itself, with everything in it, and comes back here when the connection does\./);
    expect(words, "nobody knows how long").not.toMatch(/\d|minute|soon/);
    expect(document.title).toMatch(/^The phone has no connection/);
    const field = screen.getByRole("textbox");
    expect(field).toHaveAttribute("readonly");
    expect(field).toHaveAccessibleDescription("You can type again when the phone is back.");
    fireEvent.keyDown(canvas, { key: "a" });
    fireEvent.keyDown(field, { key: "Backspace" });
    for (const name of ["Turn", "Restart app", "Delete", "Enter"]) expect(screen.getByRole("button", { name, hidden: true })).toBeDisabled();
    expect(sent()).toHaveLength(was);
    is("running");
    expect(says()).toEqual(nothing);
    for (const name of ["Turn", "Restart app", "Delete", "Enter"]) expect(screen.getByRole("button", { name, hidden: true })).toBeEnabled();
    is("away");
    await press("End it");
    const question = screen.getByRole("dialog", { name: "End the demo?" });
    await act(async () => fireEvent.click(within(question).getByRole("button", { name: "End it" })));
    expect(sent().at(-1)).toEqual({ t: "end" });
  });

  it("from the press on, also when the device is still at something else", async () => {
    await choose("Restart app");
    expect(says()).toEqual(both(OPENS));
    fireEvent(canvas, new MouseEvent("pointerdown", { button: 0, clientX: 50, clientY: 100, bubbles: true }));
    expect(touches()).toEqual([]);
    is("launching");
    expect(says()).toEqual(both(OPENS));
    is("running");
    expect(says()).toEqual(nothing);

    await choose("Restart app");
    lose(); // nobody knows whether the wish got there: the new line says how it is
    say({ t: "demo", ...demo, state: "running" });
    is("running");
    expect(says()).toEqual(nothing);
  });

  it("the finger of the keys rests too, and what he types waits for the app", async () => {
    await choose("Tap with keys");
    vi.useFakeTimers({ now: Date.now() });
    fireEvent.keyDown(canvas, { key: "ArrowUp", shiftKey: true });
    is("launching");
    expect(touches()).toEqual(["down 0.5 0.6", "up 0.5 0.6"]);
    vi.advanceTimersByTime(1000);
    fireEvent.keyDown(canvas, { key: "Enter" });
    fireEvent.keyUp(canvas, { key: "Enter" });
    expect(touches()).toHaveLength(2);
    fireEvent.keyDown(canvas, { key: "a" });
    expect(Socket.all.at(-1)!.sent.at(-1)).toEqual({ t: "text", text: "a" });
  });
});
