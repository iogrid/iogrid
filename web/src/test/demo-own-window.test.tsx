/** On a computer the phone has a window of its own. Here is each of the two alone, and a test plays the other one. */
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Demo } from "@/app/demo/demo";
import { fit } from "@/lib/demo/own-window";

/** The time zone of this machine, which the page says behind its key. */
const itsZone = { t: "zone", name: expect.any(String) };

const REFERENCE = "r".repeat(43);
const demo = { t: "demo", state: "waiting", app: "Shop", place: 1, waited_seconds: 0 };
const started = { ...demo, id: "d1", viewer_key: "k" };

/** A channel that hands over at once. In a browser it is a moment later. */
class Channel {
  static all = new Set<Channel>();
  onmessage: ((e: { data: unknown }) => void) | null = null;
  constructor(readonly name: string) {
    Channel.all.add(this);
  }
  postMessage(data: unknown) {
    for (const other of [...Channel.all]) if (other !== this && other.name === this.name) other.onmessage?.({ data: structuredClone(data) });
  }
  close() {
    Channel.all.delete(this);
  }
}

class Socket {
  static all: Socket[] = [];
  onopen: (() => void) | null = null;
  onmessage: ((e: { data: unknown }) => void) | null = null;
  onclose: ((e: { code: number }) => void) | null = null;
  sent: object[] = [];
  constructor(readonly url: string) {
    Socket.all.push(this);
  }
  send(text: string) {
    const said = JSON.parse(text) as { t: string };
    if (said.t !== "line") this.sent.push(said);
  }
  close() {}
}

/** The window that the browser gives: its other side is played by these tests. */
interface Given {
  closed: boolean;
  opener: unknown;
  menubar: { visible: boolean };
  location: { href: string };
  focus(): void;
  close(): void;
}
let given: Given;
/** What the tab knew in the moment the window was opened: this the window gets a copy of. */
let copied: Record<string, unknown>;
const opened = vi.fn((_address: string, _name: string, _how?: string): Given | null => {
  copied = stored();
  return given;
});
const stored = () => JSON.parse(sessionStorage.getItem("iogrid-demo") ?? "{}") as Record<string, unknown>;

let answer: () => Response;
const fetched = vi.fn((_url: string, _init: RequestInit) => Promise.resolve(answer()));
const come = (hash = "") => {
  window.history.replaceState(null, "", `/demo${hash}`);
  return render(<Demo buildUrl="https://build.example" />);
};
const press = (name: string) => act(async () => void fireEvent.click(screen.getByRole("button", { name })));
const pass = (seconds: number) => act(async () => void (await vi.advanceTimersByTimeAsync(seconds * 1000)));

beforeEach(() => {
  vi.useFakeTimers();
  sessionStorage.clear();
  localStorage.clear();
  window.name = "";
  document.title = "";
  Channel.all.clear();
  Socket.all = [];
  given = { closed: false, opener: window, menubar: { visible: false }, location: { href: "/demo?window" }, focus: vi.fn(), close: vi.fn() };
  answer = () => new Response(JSON.stringify(started), { status: 201 });
  opened.mockClear();
  fetched.mockClear();
  vi.stubGlobal("open", opened);
  vi.stubGlobal("fetch", fetched);
  vi.stubGlobal("WebSocket", Socket);
  vi.stubGlobal("BroadcastChannel", Channel);
  vi.stubGlobal("screen", { availWidth: 1440, availHeight: 875, availLeft: 0, availTop: 25 });
  vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockReturnValue(null);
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
  window.name = "";
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

const OPEN = "The phone is open in its own window.";
const CLOSED = "The window with the phone was closed.";
const heading = () => screen.getByRole("heading", { level: 1 }).textContent;

describe("the page that opens the window", () => {
  /** What the page says to the window. */
  let heard: object[];
  let other: Channel;
  const tell = (here: object) => act(() => other.postMessage({ t: "here", here }));
  /** The window is there, and answers. */
  const isThere = () => {
    other = new Channel(opened.mock.calls.at(-1)![1]);
    heard = [];
    other.onmessage = ({ data }) => heard.push(data as object);
  };
  const isOpen = async () => {
    come(`#${REFERENCE}`);
    await press("Open");
    isThere();
    tell({ at: "open", id: "d1", key: "k", says: "Your demo is starting" });
  };

  it("opens one in the click, in the shape of a phone, and starts nothing itself", async () => {
    come(`#${REFERENCE}`);
    expect(opened).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Open" }));
    expect(opened, "in the click itself, or no browser allows it").toHaveBeenCalledOnce();
    const [address, name, how] = opened.mock.calls[0]!;
    expect(address).toBe("/demo?window");
    expect(name).toMatch(/^iogrid-phone-[0-9a-f-]{36}$/);
    expect(how).toBe("popup,width=391,height=875,left=525,top=25");
    expect(copied).toEqual({ reference: REFERENCE, begins: true });
    expect(given.opener, "it has no way back into this page").toBeNull();
    expect(stored(), "loaded again, this page starts nothing").toEqual({ reference: REFERENCE, own: name });

    await pass(3);
    expect(heading()).toBe(OPEN);
    expect(fetched).not.toHaveBeenCalled();
    expect(Socket.all).toHaveLength(0);
  });

  it.each([
    ["the browser opens none", () => opened.mockReturnValueOnce(null)],
    ["it is closed at once", () => (given.closed = true)],
    ["it is a tab", () => (given.menubar.visible = true)],
    ["the two could not talk", () => vi.stubGlobal("BroadcastChannel", undefined)],
  ])("has the phone itself where %s", async (_, so) => {
    so();
    come(`#${REFERENCE}`);
    await press("Open");
    expect(heading()).toBe("Waiting to start Shop");
    expect(fetched).toHaveBeenCalledOnce();
    expect(Socket.all).toHaveLength(1);
    expect(document.querySelector("[data-full]"), "all of the page").toBeVisible();
    expect(stored()).toEqual({ reference: REFERENCE, id: "d1", key: "k", start: expect.anything() as object });
    if (given.menubar.visible) expect(given.close).toHaveBeenCalledOnce();
  });

  it("says how it stands, and ends it", async () => {
    come(`#${REFERENCE}`);
    await press("Open");
    isThere();
    expect(screen.queryByRole("button", { name: "End the demo" }), "there is none yet").toBeNull();
    tell({ at: "open", id: "d1", key: "k", says: "Shop is ready" });
    expect(document.title).toBe("Shop is ready — iogrid");
    expect(stored()).toMatchObject({ id: "d1", key: "k" });
    await press("End the demo");
    expect(heard).toEqual([]);
    await press("End it");
    expect(heard).toEqual([{ t: "end" }]);
    tell({ at: "over", words: { title: "You have ended the demo.", text: "The machine is deleted.", again: true }, mine: true });
    expect(heard.at(-1), "nobody needs that window any more").toEqual({ t: "close" });
    expect(heading()).toBe("You have ended the demo.");
    await pass(30);
    expect(heading(), "it is closed, and that is no news").toBe("You have ended the demo.");
    expect(stored()).toMatchObject({ reference: REFERENCE });
    expect(stored().id).toBeUndefined();
    await press("Start again");
    expect(opened).toHaveBeenCalledTimes(2);
    expect(copied).toEqual({ reference: REFERENCE, begins: true });
    expect(heading()).toBe(OPEN);
  });

  it("has no other start where the phone says that it would end at once", async () => {
    await isOpen();
    tell({ at: "over", words: { title: "This phone is not paid for any more.", text: "Please tell the person who gave you the link.", again: false } });
    expect(heading()).toBe("This phone is not paid for any more.");
    expect(screen.queryByRole("button", { name: "Start again" })).toBeNull();
  });

  it("leaves the window there when the demo ended by itself: he looks at that one", async () => {
    await isOpen();
    tell({ at: "over", words: { title: "The time is over.", text: "Three hours.", again: true } });
    expect(heading()).toBe("The time is over.");
    expect(heard).not.toContainEqual({ t: "close" });
  });

  /** A window that is there and answers. */
  const answers = (name: string, more: object = {}) => {
    other = new Channel(name);
    other.onmessage = ({ data }) => {
      if ((data as { t: string }).t === "there") other.postMessage({ t: "here", here: { at: "open", id: "d1", key: "k", ...more } });
    };
  };
  /** What a page of this browser has left in its memory. */
  const wasHere = (own?: string, id = "d1") =>
    localStorage.setItem("iogrid-demo", JSON.stringify([{ reference: REFERENCE, id, key: "k", own }]));
  const states = (says: () => Response) => (answer = says);
  const lives = (more: object = {}) => () => new Response(JSON.stringify({ ...started, state: "running", ...more }), { status: 200 });
  const isClosed = async () => {
    other.close();
    await pass(1);
    expect(heading()).toBe(OPEN);
    await pass(2);
  };

  it("says when it was closed, and opens the same demo again", async () => {
    await isOpen();
    states(lives({ away_seconds: 300 }));
    tell({ at: "open", id: "d1", key: "k", stays: false });
    await isClosed();
    expect(heading()).toBe(CLOSED);
    expect(screen.getByText("You can open it again and go on. If you do not, the demo ends soon, unless a machine becomes free before that.")).toBeVisible();
    await press("Open it again");
    expect(copied, "the same demo, and no second start").toEqual({ reference: REFERENCE, id: "d1", key: "k" });
    expect(opened.mock.calls[1]![1]).not.toBe(opened.mock.calls[0]![1]);
    expect(heading()).toBe(OPEN);
  });

  it("says of a phone that goes on that it does, before and after the window is closed", async () => {
    await isOpen();
    expect(screen.getByText("You use the app there. You can leave this page as it is."), "it has not said it yet").toBeVisible();
    states(lives());
    tell({ at: "open", id: "d1", key: "k", stays: true });
    expect(screen.getByText(/If you close that window, the phone goes on, and you can open it again here\./)).toBeVisible();
    await isClosed();
    expect(heading()).toBe(CLOSED);
    expect(screen.getByText("The phone goes on without it. You can open it again, or end the demo.")).toBeVisible();
    expect(fetched.mock.lastCall![0]).toBe("https://build.example/v1/demos/d1/state");
  });

  it("says that it ends soon where our service has said that", async () => {
    await isOpen();
    tell({ at: "open", id: "d1", key: "k", stays: false });
    expect(screen.getByText(/After you close that window, the demo ends soon, unless a machine becomes free before that\.$/)).toBeVisible();
  });

  it("asks again while it is closed: a Mac can become free", async () => {
    await isOpen();
    states(lives({ away_seconds: 300 }));
    await isClosed();
    expect(screen.getByText(/the demo ends soon/)).toBeVisible();
    states(() => new Response("", { status: 502 }));
    await pass(5);
    states(lives());
    await pass(5);
    expect(screen.getByText("The phone goes on without it. You can open it again, or end the demo.")).toBeVisible();
    const asked = fetched.mock.calls.length;
    await pass(60);
    expect(fetched, "from there on it goes on").toHaveBeenCalledTimes(asked);
  });

  it("asks no more when the window is there again", async () => {
    await isOpen();
    states(lives({ away_seconds: 300 }));
    await isClosed();
    answers(opened.mock.calls[0]![1], { stays: false });
    await pass(1);
    const asked = fetched.mock.calls.length;
    await pass(60);
    expect(heading()).toBe(OPEN);
    expect(fetched).toHaveBeenCalledTimes(asked);
  });

  it("says why, when the demo ends while the window is closed", async () => {
    await isOpen();
    states(lives({ away_seconds: 300 }));
    await isClosed();
    states(lives({ state: "ended", reason: "left" }));
    await pass(5);
    expect(heading()).not.toBe(CLOSED);
    expect(stored()).toEqual({ reference: REFERENCE });
  });

  it("promises nothing when our service does not answer", async () => {
    await isOpen();
    states(() => new Response("", { status: 502 }));
    await isClosed();
    expect(screen.getByText("You can open it again and go on, or end the demo.")).toBeVisible();
  });

  it.each([
    ["ended", { state: "ended", reason: "ended_by_visitor" }, "You have ended the demo."],
    ["ended for another reason", { state: "ended", reason: "idle" }, undefined],
  ])("is closed after the demo has %s: it says that", async (_, more, title) => {
    await isOpen();
    states(lives(more));
    await isClosed();
    expect(heading()).not.toBe(CLOSED);
    if (title) expect(heading()).toBe(title);
    expect(stored()).toEqual({ reference: REFERENCE });
    expect(localStorage.getItem("iogrid-demo")).toBeNull();
  });

  it("is closed, and nobody knows the demo any more: the page with Open", async () => {
    await isOpen();
    states(() => new Response(JSON.stringify({ error: "not_found" }), { status: 404 }));
    await isClosed();
    expect(screen.getByRole("button", { name: "Open" })).toBeEnabled();
    expect(stored()).toEqual({ reference: REFERENCE });
  });

  it("ends the demo itself when there is no window that could", async () => {
    await isOpen();
    states(lives());
    await isClosed();
    await press("End the demo");
    expect(Socket.all, "he was only asked").toHaveLength(0);
    await press("End it");
    expect(Socket.all).toHaveLength(1);
    act(() => Socket.all[0]!.onopen!());
    expect(Socket.all[0]!.sent).toEqual([{ t: "view", key: "k" }, itsZone]);
    act(() => Socket.all[0]!.onmessage!({ data: JSON.stringify({ ...demo, t: "demo", state: "running" }) }));
    expect(Socket.all[0]!.sent).toContainEqual({ t: "end" });
    act(() => Socket.all[0]!.onmessage!({ data: JSON.stringify({ ...demo, t: "demo", state: "ended", reason: "ended_by_visitor" }) }));
    expect(heading()).toBe("You have ended the demo.");
    expect(opened).toHaveBeenCalledOnce();
  });

  it("says it here too when the end does not get through", async () => {
    await isOpen();
    tell({ at: "open", id: "d1", key: "k", stays: true, note: "The demo has not ended yet." });
    expect(screen.getByText("The demo has not ended yet.")).toBeVisible();
  });

  it("he has ended it, and closes the window before that was heard: this page goes on with it", async () => {
    await isOpen();
    states(lives());
    tell({ at: "open", id: "d1", key: "k", stays: true, ending: true });
    await isClosed();
    expect(screen.queryByRole("heading", { name: CLOSED }), "nothing to ask him").toBeNull();
    act(() => Socket.all[0]!.onopen!());
    act(() => Socket.all[0]!.onmessage!({ data: JSON.stringify({ ...demo, t: "demo", state: "running" }) }));
    expect(Socket.all[0]!.sent).toEqual([{ t: "view", key: "k" }, itsZone, { t: "end" }]);
  });

  it("waits longer for one that is still loading, and then has the page with Open", async () => {
    come(`#${REFERENCE}`);
    await press("Open");
    await pass(8);
    expect(heading()).toBe(OPEN);
    await pass(4);
    expect(screen.getByRole("button", { name: "Open" })).toBeEnabled();
    expect(stored()).toEqual({ reference: REFERENCE });
  });

  it("brings it to the front, and sees when there is none", async () => {
    await isOpen();
    await press("Bring it to the front");
    expect(opened.mock.calls[1]!.slice(0, 2)).toEqual(["", opened.mock.calls[0]![1]]);
    expect(given.focus).toHaveBeenCalledOnce();
    expect(given.close).not.toHaveBeenCalled();
    expect(heading()).toBe(OPEN);
    given.location.href = "about:blank"; // a new and empty one
    await press("Bring it to the front");
    expect(given.close).toHaveBeenCalledOnce();
    expect(heading(), "it still answers: only this page does not reach it").toBe(OPEN);
    expect(screen.getByText(/^You use the app there\. This page cannot bring it to the front\./)).toBeVisible();
    await press("Open it in a new window");
    expect(heard).toEqual([{ t: "close" }]);
    expect(copied, "the same demo").toEqual({ reference: REFERENCE, id: "d1", key: "k" });
  });

  it("finds it after it was loaded again itself", async () => {
    sessionStorage.setItem("iogrid-demo", JSON.stringify({ reference: REFERENCE, own: "iogrid-phone-1", id: "d1", key: "k" }));
    answers("iogrid-phone-1", { says: "Shop is ready" });
    come();
    await pass(5);
    expect(heading()).toBe(OPEN);
    expect(document.title).toBe("Shop is ready — iogrid");
    expect([opened, fetched].map((f) => f.mock.calls.length)).toEqual([0, 0]);
    expect(Socket.all).toHaveLength(0);
  });

  describe("comes back with the same link after every page was closed", () => {
    it("and the window is still there", async () => {
      wasHere("iogrid-phone-1");
      answers("iogrid-phone-1", { stays: true });
      come(`#${REFERENCE}`);
      await pass(3);
      expect(heading()).toBe(OPEN);
      expect(screen.getByRole("button", { name: "Open it in a new window" })).toBeVisible();
      expect(screen.queryByRole("button", { name: "Bring it to the front" }), "the browser would not let it").toBeNull();
      expect(Socket.all, "nobody takes the phone away from the window").toHaveLength(0);
    });

    it("and the window is gone: he sees at once that the phone goes on", async () => {
      wasHere("iogrid-phone-1");
      states(lives());
      come(`#${REFERENCE}`);
      expect(heading(), "neither open nor closed before it knows").toBe("One moment.");
      await pass(1);
      expect(heading()).toBe(CLOSED);
      await press("Open it again");
      expect(copied).toEqual({ reference: REFERENCE, id: "d1", key: "k" });
      expect(fetched.mock.calls.map((c) => c[0]), "nothing was started").toEqual(["https://build.example/v1/demos/d1/state"]);
    });

    it("and the demo is over: the page with Open", async () => {
      wasHere("iogrid-phone-1");
      states(() => new Response(JSON.stringify({ error: "not_found" }), { status: 404 }));
      come(`#${REFERENCE}`);
      await pass(1);
      expect(screen.getByRole("button", { name: "Open" })).toBeEnabled();
      expect(localStorage.getItem("iogrid-demo")).toBeNull();
    });

    it("and the phone was in the page itself: it is there again", () => {
      wasHere();
      come(`#${REFERENCE}`);
      expect(Socket.all).toHaveLength(1);
      expect(fetched).not.toHaveBeenCalled();
    });
  });

  describe("is not the only page with this link", () => {
    it("Open opens the phone that another one has started meanwhile", async () => {
      come(`#${REFERENCE}`);
      wasHere("iogrid-phone-1");
      const old = new Channel("iogrid-phone-1");
      const toOld: unknown[] = [];
      old.onmessage = ({ data }) => toOld.push(data);
      await press("Open");
      expect(copied, "that one, and no second start").toEqual({ reference: REFERENCE, id: "d1", key: "k" });
      expect(toOld, "there is one window with it").toEqual([{ t: "close" }]);
      expect(heading()).toBe(OPEN);
      expect(fetched).not.toHaveBeenCalled();
    });

    it.each([
      ["on a phone", () => vi.stubGlobal("matchMedia", (query: string) => ({ matches: query === "(pointer: coarse)" }))],
      ["where the browser opens no window", () => opened.mockReturnValueOnce(null)],
    ])("and %s it is here then", async (_, where) => {
      where();
      come(`#${REFERENCE}`);
      wasHere();
      await press("Open");
      expect(Socket.all).toHaveLength(1);
      expect(Socket.all[0]!.url).toContain("/v1/demos/d1/view");
      expect(fetched).not.toHaveBeenCalled();
    });

    it("follows the phone into the window of another one", async () => {
      await isOpen();
      wasHere("iogrid-phone-2");
      await isClosed();
      expect(heading(), "that one does not answer either").toBe("One moment.");
      states(lives());
      await pass(1);
      expect(heading()).toBe(CLOSED);
      wasHere("iogrid-phone-3"); // and that is opened later
      answers("iogrid-phone-3", { says: "Shop is ready" });
      await pass(5);
      expect(heading()).toBe(OPEN);
      expect(document.title).toBe("Shop is ready — iogrid");
      expect(screen.getByRole("button", { name: "Open it in a new window" }), "the browser would not let it").toBeVisible();
      expect(stored()).toEqual({ reference: REFERENCE, id: "d1", key: "k", own: "iogrid-phone-3" });
    });

    it("tells of the new demo of the other one, not of the one it knew", async () => {
      await isOpen();
      wasHere("iogrid-phone-2", "d2");
      states(lives());
      await isClosed();
      await pass(1);
      expect(heading()).toBe(CLOSED);
      expect(fetched.mock.lastCall![0]).toBe("https://build.example/v1/demos/d2/state");
      await press("Open it again");
      expect(copied).toEqual({ reference: REFERENCE, id: "d2", key: "k" });
    });

    it("still has the demo when its window did not have it any more", async () => {
      await isOpen();
      tell({ at: "open" }); // the phone is on another page now, and this window says so
      wasHere();
      states(lives());
      await isClosed();
      expect(heading()).toBe(CLOSED);
      expect(screen.getByRole("button", { name: "End the demo" })).toBeVisible();
      await press("Open it again");
      expect(copied).toEqual({ reference: REFERENCE, id: "d1", key: "k" });
    });
  });
});

describe("the window", () => {
  let page: Channel;
  let heard: { t: string; here?: Record<string, unknown> }[];
  const resized = vi.fn();
  const moved = vi.fn();
  beforeEach(() => {
    window.name = "iogrid-phone-1";
    page = new Channel(window.name);
    heard = [];
    page.onmessage = ({ data }) => heard.push(data as (typeof heard)[number]);
    resized.mockClear();
    moved.mockClear();
    vi.stubGlobal("resizeTo", resized);
    vi.stubGlobal("moveTo", moved);
  });
  const begins = () => sessionStorage.setItem("iogrid-demo", JSON.stringify({ reference: REFERENCE, begins: true }));
  const say = (m: object) => act(() => Socket.all.at(-1)!.onmessage!({ data: JSON.stringify(m) }));

  it("starts the demo by itself, once", async () => {
    begins();
    come();
    await pass(0);
    expect(fetched).toHaveBeenCalledOnce();
    expect(opened).not.toHaveBeenCalled();
    expect(stored().begins).toBeUndefined();
    cleanup(); // loaded again
    come();
    await pass(0);
    expect(fetched).toHaveBeenCalledOnce();
    expect(Socket.all).toHaveLength(2);
  });

  it("is loaded again before the answer: then he presses Open there", async () => {
    begins();
    fetched.mockReturnValueOnce(new Promise(() => {}));
    come();
    await pass(0);
    cleanup();
    come();
    expect(fetched).toHaveBeenCalledOnce();
    // The first start has got through: this browser never heard which demo it is.
    answer = () => new Response(JSON.stringify({ error: "already_running" }), { status: 409 });
    await press("Open");
    expect(fetched).toHaveBeenCalledTimes(2);
    expect(heading()).toBe("Someone is using this link right now.");
    expect(opened, "it is in its window already").not.toHaveBeenCalled();
  });

  it("says how it stands, also when it is asked, and does what the page wants", async () => {
    begins();
    come();
    await pass(0);
    expect(heard.at(-1)).toEqual({ t: "here", here: { at: "open", id: "d1", key: "k", says: "Waiting for a free machine", stays: true } });
    say({ ...demo, state: "starting", away_seconds: 300 });
    expect(heard.at(-1)!.here).toMatchObject({ says: "Your demo is starting", stays: false });
    say({ ...demo, state: "starting" });
    expect(heard.at(-1)!.here).toMatchObject({ stays: true });
    const before = heard.length;
    act(() => page.postMessage({ t: "there" }));
    expect(heard).toHaveLength(before + 1);
    expect(heard.at(-1)).toEqual(heard.at(-2));

    act(() => page.postMessage({ t: "end" }));
    expect(Socket.all[0]!.sent).toContainEqual({ t: "end" });
    expect(heard.at(-1)!.here).toMatchObject({ says: "Ending the demo", ending: true });
    expect(JSON.parse(localStorage.getItem("iogrid-demo")!), "for whatever page finds it next").toEqual([expect.objectContaining({ id: "d1", ending: true })]);
    say({ ...demo, state: "ended", reason: "ended_by_visitor" });
    expect(heard.at(-1)!.here).toMatchObject({ at: "over", mine: true, words: { title: "You have ended the demo." } });
    const closes = vi.spyOn(window, "close").mockImplementation(() => {});
    act(() => page.postMessage({ t: "close" }));
    expect(closes).toHaveBeenCalledOnce();
  });

  it("tells the page behind that the demo has not ended yet, when the end does not get through", async () => {
    begins();
    come();
    await pass(0);
    say({ ...demo, state: "starting" });
    act(() => page.postMessage({ t: "end" }));
    expect(heard.at(-1)!.here!.note).toBe("We are ending the demo.");
    await pass(4);
    expect(heard.at(-1)!.here!.note).toMatch(/^The demo has not ended yet: /);
  });

  it("without credit the page behind says why too, and offers no other start", async () => {
    begins();
    come();
    await pass(0);
    say({ ...demo, state: "ended", reason: "no_credit" });
    expect(heard.at(-1)!.here).toMatchObject({ at: "over", mine: false, words: { title: "This phone is not paid for any more.", again: false } });
  });

  it("does not say it was he when it was not", async () => {
    begins();
    come();
    await pass(0);
    say({ ...demo, state: "ended", reason: "time_over" });
    expect(heard.at(-1)!.here).toMatchObject({ at: "over", mine: false });
  });

  it("is kept for this browser with its name, so that a page that comes later finds it", async () => {
    begins();
    come();
    await pass(0);
    expect(JSON.parse(localStorage.getItem("iogrid-demo")!)).toEqual([expect.objectContaining({ reference: REFERENCE, id: "d1", key: started.viewer_key, own: "iogrid-phone-1" })]);
    say({ ...demo, state: "ended", reason: "ended_by_maker" });
    expect(localStorage.getItem("iogrid-demo")).toBeNull();
  });

  it("says nothing of the link to the page", async () => {
    begins();
    come();
    await pass(0);
    expect(JSON.stringify(heard)).not.toContain(REFERENCE);
  });

  // In rem: 1 beside the phone and below it, above it the bar (6.5, and 3.5 where it is wide) and 0.25. The iPhone is 1.074 by 2.248 times
  // the shorter side of its picture, the Android phone 1.068 by 1.930.
  describe("takes the shape of the phone, its body and its bar", () => {
    /** A window with so much for the page, with a bar of 60 above it. */
    const is = (width: number, height: number, x = 0, y = 25) =>
      Object.assign(window, { innerWidth: width, innerHeight: height, outerWidth: width, outerHeight: height + 60, screenX: x, screenY: y });

    it("as high as the screen lets it", () => {
      is(402, 875, 519);
      fit();
      expect(resized).toHaveBeenCalledWith(363, 875); // 815 for the page, 691 for the phone
      expect(moved).toHaveBeenCalledWith(539, 25);
    });

    it("and leaves it alone where it is right", () => {
      is(363, 815, 539);
      fit();
      expect(resized).not.toHaveBeenCalled();
    });

    it("another one for another phone", () => {
      is(363, 815, 539);
      fit(720 / 1280, "android");
      expect(resized).toHaveBeenCalledWith(415, 875);
    });

    it("turned, it is as large as before, and on the screen", () => {
      is(363, 815, 1000);
      fit(874 / 402, "ios", true);
      expect(resized).toHaveBeenCalledWith(723, 467); // 691 for the phone, and one row above it
      expect(moved).toHaveBeenCalledWith(717, 229);
    });

    it("smaller by hand it stays so when he turns the phone", () => {
      is(200, 435, 100, 100);
      fit(874 / 402, "ios", true);
      expect(resized).toHaveBeenCalledWith(360, 333);
    });

    it("no wider than the screen", () => {
      vi.stubGlobal("screen", { availWidth: 600, availHeight: 875 });
      is(363, 815);
      fit(874 / 402, "ios", true);
      expect(resized).toHaveBeenCalledWith(600, 456);
      expect(moved).toHaveBeenCalledWith(0, 235);
    });
  });
});
