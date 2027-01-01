/** The page of one phone for its owner, with a made-up service. From the start on it is the page of a demo (demo-page.test.tsx). */
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { OwnPhone } from "@/app/phone/[id]/own-phone";
import type { ToServer } from "@/lib/demo/protocol";
import { markPaid, paidFor, takeWish } from "@/lib/pay-and-open";
import { clock, OWNER, pausesHere, when, type Phone, type PhoneCredit } from "@/lib/phones";

import { settles } from "./settles";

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
  open = false;
  private opens?: () => void;
  get onopen() {
    return this.opens;
  }
  set onopen(opens: (() => void) | undefined) {
    this.opens = () => {
      this.open = true;
      opens?.();
    };
  }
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

let state: Phone["state"];
let more: Partial<Phone>;
let stays: boolean;
/** Of the opening, once it has a picture. */
let picture_at: string | undefined;
let credit: PhoneCredit;
const GRID = 1_000_000_000;
let refused: Record<string, [number, string]>;
/** This installation writes mails. */
let mails = false;
/** What is sold to him, with his purchases. Undefined: he may not buy. */
let shop: object | undefined;
const TOPUP = "77777777-7777-4777-8777-777777777777";
const sells = (...topups: object[]) => ({ sells: true, broken: false, unit: String(GRID), unit_price: 8, currency: "USD", unit_minutes: 1, min_units: 10, max_units: 1000, label: "", test: true, topups });
/** The page has this size. A phone in it has the shape 200 to 400. */
const size = (width: number, height: number) => Object.assign(window, { innerWidth: width, innerHeight: height });
const fetched = vi.fn(async (url: string, init: RequestInit = {}) => {
  const { pathname, searchParams } = new URL(url, "http://localhost");
  if (init.method === "POST" && pathname.endsWith("/billing/topups")) return Response.json({ id: TOPUP, pay_at: "https://pay.example/1", state: "waiting" }, { status: 201 });
  if (pathname === "/api/v1/account/notifications") return Response.json({ prefs: null, mails });
  expect(searchParams.get("workspace_id")).toBe(WORKSPACE);
  const call = `${init.method ?? "GET"} ${pathname.replace(PLACE, "") || "/"}`;
  const no = refused[call];
  if (no) return Response.json({ error: no[1] }, { status: no[0] });
  if (call === "POST /open") return Response.json({ id: "d1", viewer_key: "k".repeat(43), ...demo }, { status: state === "running" ? 200 : 201 });
  if (pathname.endsWith("/billing/topups")) return shop ? Response.json(shop) : Response.json({ error: "owner_or_admin_only" }, { status: 403 });
  const last = state === "paused" ? { last: { at: "2026-12-26T00:00:00Z", reason: "paused" } } : {};
  const phone = { id: ID, name: "For Ada", app: "Shop", platform: "android", stays, state, ...last, ...more };
  if (call === "GET /api/v1/customer/phones") return Response.json({ phones: [{ ...phone, opening: { number: 1, ...demo, picture_at } }], credit });
  return Response.json(phone);
});
/** What the page has said when it opened the phone. */
const chosen = () => fetched.mock.calls.filter(([url, init]) => init?.method === "POST" && url.includes("/open")).map(([, init]) => (init!.body ? (JSON.parse(String(init!.body)) as object) : undefined));
const later = (ms: number) => act(async () => void (await vi.advanceTimersByTimeAsync(ms)));
const opened = () => fetched.mock.calls.filter(([, init]) => init?.method === "POST").length;

/** What the relay says, on a line that is open: one that never opens is given up after ten seconds, and a long test on a busy machine takes longer. */
const say = (m: object) =>
  act(async () => {
    const line = Socket.all.at(-1)!;
    if (!line.open) line.onopen!();
    line.onmessage!({ data: JSON.stringify(m) });
  });
const show = async () => {
  render(<OwnPhone buildUrl="https://build.example" id={ID} workspace={WORKSPACE} />);
  await act(async () => {});
};
const press = async (name: string) => {
  await settles(screen.getByRole("button", { name }));
  await tooSoon(name);
};
/** The second press of a double one, or any other that comes before he can have read what stands there. */
const tooSoon = async (name: string) => {
  await act(async () => {
    const button = screen.getByRole("button", { name });
    button.focus();
    fireEvent.click(button);
  });
};
/** He has pressed "Open" on the page with all phones. */
const begins = () => sessionStorage.setItem("iogrid-phone-begins", ID);
const picture = async (hello: object = {}) => {
  await say({ t: "demo", ...demo, state: "running" });
  await say({ t: "hello", width: 200, height: 400, codec: "jpeg", device: "Android phone", platform: "android", ...hello });
  const data = Uint8Array.from({ length: 20 }, (_, i) => (i === 0 ? 2 : i === 1 ? 1 : 0)).buffer;
  await act(async () => Socket.all.at(-1)!.onmessage!({ data }));
};
/** What the machine says of an Android with this form. */
const form = (width: number, height: number, density: number) => ({ width, height, scale: density / 160 });
const closed = vi.fn();
/** It is used with a finger. Else it is a computer: there the phone lies in its body, and what one can do stands above it. */
const mobile = () => vi.stubGlobal("matchMedia", (q: string) => ({ matches: q === "(pointer: coarse)" }));

// Some of these press thirty buttons one after another, or wait through minutes: on a busy machine that is more than 5 seconds.
vi.setConfig({ testTimeout: 20_000 });

beforeEach(() => {
  sessionStorage.clear();
  localStorage.clear();
  window.name = "";
  state = "paused";
  more = {};
  stays = true;
  picture_at = undefined;
  credit = {
    balance: String(23 * GRID),
    available: "0",
    used: "0",
    frozen: false,
    prices_per_minute: { ios: String(GRID / 2), android: String(GRID / 2) },
  };
  refused = {};
  shop = undefined;
  size(420, 840);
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
    expect(screen.getByRole("heading", { name: "For Ada is paused." })).toBeVisible();
    expect(screen.getByText("It uses GRID by the minute, from the moment it is open until you pause it.")).toBeVisible();
    expect(opened()).toBe(0);
    await press("Open it");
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
    expect(screen.getByRole("progressbar", { name: "How far it is" })).toBeInTheDocument();
    expect(screen.getAllByText("It costs nothing until it is open.")[0]).toBeVisible();
    await say({ t: "demo", ...demo, state: "waiting", place: 3 });
    all.push(document.body.textContent, document.title);
    await picture();
    await press("More");
    all.push(document.body.textContent, document.title);
    expect(screen.getByRole("button", { name: "Pause" })).toHaveAccessibleDescription("If you only close this page, it stays open and goes on costing.");
    // One that a program has opened, with the limit that it has said.
    await say({ t: "demo", ...demo, state: "running", idle_seconds: 600 });
    expect(screen.getByRole("button", { name: "Pause" })).toHaveAccessibleDescription(
      "If you only close this page, it stays open and goes on costing, until nobody has touched it for 10 minutes. Then it pauses by itself.",
    );
    await say({ t: "warning", reason: "no_credit", seconds: 300 });
    all.push(document.body.textContent);
    expect(all.join(" ")).not.toMatch(/demo|maker|visitor|deleted|token|machine|workspace/i);
  });

  it("says it in one sentence when it did not open in the size that its owner has chosen", async () => {
    more = { size: "tablet" };
    begins();
    await show();
    await picture(form(720, 1280, 320));
    expect(screen.getByText("This time it opened as a small phone: the Mac under it cannot do a tablet yet. All that is on it is the same.")).toBeVisible();
    await press("Close this message");
    expect(screen.queryByText(/This time it opened as/)).toBeNull();
  });

  it("says it of an iPhone that is none of the size, also when the program of its machine is from before", async () => {
    more = { platform: "ios", size: "tablet" };
    begins();
    await show();
    await picture({ ...form(800, 1744, 320), platform: "ios" });
    expect(screen.getByText("This time it opened as a normal iPhone: the Mac under it cannot do an iPad yet. All that is on it is the same.")).toBeVisible();
  });

  it.each([
    ["the chosen size", { size: "tablet" }, form(1000, 1600, 200)],
    ["the chosen size, turned", { size: "normal" }, form(1600, 720, 280)],
    ["the size of this opening, while the next one has another", { size: "tablet", opening: { number: 1, ...demo, size: "small" } }, form(720, 1280, 320)],
    ["an iPhone at a service without sizes for it", { platform: "ios" }, { ...form(1206, 2622, 480), platform: "ios" }],
    ["an iPhone of the chosen size", { platform: "ios", size: "normal" }, { ...form(800, 1744, 320), platform: "ios" }],
  ] as [string, Partial<Phone>, object][])("says nothing about the size when it is %s", async (_, its, hello) => {
    more = its;
    begins();
    await show();
    await picture(hello);
    expect(screen.getByRole("button", { name: "Pause" })).toBeInTheDocument();
    expect(screen.queryByText(/This time it opened as/)).toBeNull();
  });

  describe("while it opens", () => {
    const steps = () => [...document.querySelectorAll(".rl:not(.up) .steps li")].map((li) => li.textContent);
    const number = () => document.querySelector(".rl:not(.up) .rn")?.textContent;

    it("counts the seconds, and the colour rises with them", async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      begins();
      await show();
      expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("until For Ada opens");
      expect(number()).toBe("30 seconds");
      await say({ t: "demo", ...demo });
      expect(steps()).toEqual(["A Mac takes your phone, now", "The phone starts", "Your things go back on it", "It opens"]);
      await later(6_000);
      const left = Number(number()!.split(" ")[0]);
      expect(left).toBeGreaterThan(20);
      expect(left).toBeLessThan(28);
      const rise = () => Number(document.querySelector<HTMLElement>(".rise")!.style.getPropertyValue("--rise").replace("%", ""));
      const before = rise();
      expect(before).toBeGreaterThan(5);
      await say({ t: "state", state: "booting" });
      expect(steps()[1]).toBe("The phone starts, now");
      await later(3_000);
      expect(rise()).toBeGreaterThan(before);
      expect(screen.getByRole("progressbar")).toHaveAttribute("aria-valuetext", expect.stringMatching(/^about \d+ seconds$/));
    });

    it("makes no number up when it takes longer than usual", async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      begins();
      await show();
      await say({ t: "demo", ...demo });
      await later(60_000);
      expect(number()).toBeUndefined();
      expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("For Ada takes longer than usual.");
    });

    it("says how many are before him, and that he keeps his place, and no time", async () => {
      begins();
      await show();
      await say({ t: "demo", ...demo, state: "waiting", place: 3, waited_seconds: 5 });
      expect(screen.getByRole("heading", { level: 1, name: "Two are before you." })).toBeVisible();
      expect(screen.getByText(/^For Ada opens by itself\. Keep this page open so long, it keeps your place\. It costs nothing until it is open\.$/)).toBeVisible();
      expect(document.body).not.toHaveTextContent(/about \d+ minutes/);
      await say({ t: "demo", ...demo, state: "waiting", place: 1, waited_seconds: 5 });
      expect(screen.queryByText(/before you/), "a moment is no line").toBeNull();
      expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("until For Ada opens");
      await say({ t: "demo", ...demo, state: "waiting", place: 1, waited_seconds: 25 });
      expect(screen.getByRole("heading", { level: 1, name: "You are next." })).toBeVisible();
    });

    it.each([
      ["android", undefined, "No connected computer can open it right now.", /^For Ada opens by itself if one comes within 24 hours\. You can close this page\. It costs nothing until it is open\.$/],
      ["ios", "a trusted Mac with macOS 26 or newer", "No connected Mac can open it right now.", /^A trusted Mac with macOS 26 or newer can, and none is here now\. For Ada opens by itself if one comes/],
    ])("says at once that nothing connected can open it (%s), and goes on when one is back", async (platform, could_run, title, text) => {
      begins();
      await show();
      await say({ t: "demo", ...demo, platform, state: "waiting", place: 1, machine: true, builds_before: 0, none_can: true, could_run, waited_seconds: 2 });
      expect(screen.getByRole("heading", { level: 1, name: title })).toBeVisible();
      expect(screen.getByText(text)).toBeVisible();
      expect(document.body, "there is no line, so nothing is counted").not.toHaveTextContent(/You have been waiting|before you|place in the line/);
      expect(screen.getByText("If it opens while you are away, it pauses after 15 minutes, and only these cost GRID.")).toBeVisible();
      await say({ t: "demo", ...demo, platform, state: "starting", waited_seconds: 5 });
      expect(screen.queryByText(title)).toBeNull();
    });

    it("stops when he wants it, and not by the second of two quick presses", async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      begins();
      await show();
      await act(async () => Socket.all[0]!.onopen!());
      await say({ t: "demo", ...demo });
      await tooSoon("Stop");
      expect(Socket.all[0]!.sent.map((m) => m.t)).not.toContain("end");
      await later(1_100);
      await press("Stop");
      expect(Socket.all[0]!.sent.at(-1)).toEqual({ t: "end" });
    });

    it("has other words the first time: nothing goes back on it yet", async () => {
      more = { last: undefined };
      state = "saving"; // the made-up service says no last time then
      begins();
      await show();
      await say({ t: "demo", ...demo });
      expect(steps()[2]).toBe("Your app goes on it");
    });
  });

  it("shows in its menu what it has used and what is left", async () => {
    mobile();
    picture_at = new Date(Date.now() - 11.5 * 60_000).toISOString();
    begins();
    await show();
    await picture();
    await press("Menu");
    const menu = within(screen.getByRole("dialog", { name: "For Ada" }));
    expect(menu.getByTestId("used")).toHaveTextContent("6 GRID so far 23 left");
    expect(menu.getByTitle("23 GRID left, enough for 46 minutes"), "how long that is, for whoever asks").toBeVisible();
    const buy = menu.getByRole("link", { name: "Buy GRID" });
    expect(buy).toHaveAttribute("href", `/balance?workspace=${WORKSPACE}`);
    expect(buy, "the phone stays").toHaveAttribute("target", "_blank");
    // He has bought some in the other tab.
    credit.balance = String(33 * GRID);
    await act(async () => void window.dispatchEvent(new Event("focus")));
    expect(menu.getByTestId("used")).toHaveTextContent("33 left");
    // The menu opens again: a second look.
    await press("Close the menu");
    credit.balance = String(13 * GRID);
    await press("Menu");
    expect(menu.getByTestId("used")).toHaveTextContent("13 left");
    // No answer: the last numbers stay.
    refused["GET /api/v1/customer/phones"] = [503, "busy"];
    await act(async () => void window.dispatchEvent(new Event("focus")));
    expect(menu.getByTestId("used")).toHaveTextContent("13 left");
  });

  it("leads to buying when the GRID run out, beside the phone", async () => {
    more = { keeps_data: true };
    begins();
    await show();
    await picture();
    expect(document.body).not.toHaveTextContent("minutes left.");
    await say({ t: "warning", reason: "no_credit", seconds: 300 });
    const line = screen.getByText("5 minutes left.").closest(".lowl")!;
    expect(line).toHaveTextContent("5 minutes left. Then it pauses, nothing is lost.");
    const buy = within(line as HTMLElement).getByRole("link", { name: "Buy GRID" });
    expect(buy).toHaveAttribute("href", `/balance?workspace=${WORKSPACE}`);
    expect(buy).toHaveAttribute("target", "_blank");
    expect(screen.getByText("Your phone closes soon. Then it pauses, nothing is lost."), "for a screen reader, once").toHaveAttribute("role", "status");
    await press("Close this message");
    expect(screen.queryByText("5 minutes left.")).toBeNull();
    expect(screen.getByRole("application")).toHaveFocus();
  });

  describe("beside the phone", () => {
    const COST = {
      price_per_minute: String(GRID / 2),
      low_price_per_minute: "10000000",
      first_minutes: 20,
      first_minutes_left: 13,
      day_ends_at: "2027-01-01T00:00:00Z",
      minutes: 10_700,
      storage_per_day: "0",
      storage_gb: 0,
      gb_day: "100000000",
      used_minutes: 7,
      used: String(3.5 * GRID),
    };
    const sent = () => Socket.all.at(-1)!.sent;

    it("on a wide page stands what it costs at the left, and what he can do at the right", async () => {
      size(1280, 800);
      more = { cost: COST, whole: true, keeps_data: true };
      begins();
      await show();
      await act(async () => Socket.all[0]!.onopen!());
      await picture({ buttons: ["back", "home"] });
      expect(screen.queryByRole("button", { name: "Menu" }), "nothing lies on the picture").toBeNull();
      expect(screen.getByRole("heading", { level: 1, name: "For Ada" })).toBeVisible();
      expect(screen.getByTestId("used")).toHaveTextContent("3.5 GRID so far0.5 a minute for 13 more minutes, then 0.01. Never more than 24.2 a day.23 GRID left, enough for 7 full days");
      expect(screen.getByRole("button", { name: "Pause" })).toHaveAccessibleDescription("Its apps and their files stay, open apps are closed. If you only close this page, it stays open and goes on costing.");
      await press("Home");
      await press("Back");
      await press("Turn");
      expect(sent().slice(-3)).toEqual([{ t: "button", name: "home" }, { t: "button", name: "back" }, { t: "rotate", to: "landscape" }]);
      expect(screen.getByRole("application"), "the keys go to the phone").toHaveFocus();
      const bring = screen.getByRole("link", { name: "Add app" });
      expect(bring).toHaveAttribute("href", `/phones/${ID}?workspace=${WORKSPACE}&bring=1`);
      expect(bring, "the phone stays").toHaveAttribute("target", "_blank");
      await press("More");
      const names = [...screen.getByRole("dialog", { name: "More" }).querySelectorAll("button")].map((b) => b.textContent);
      expect(names, "what stands beside the phone is not in it a second time").toEqual(["", "Keyboard", "Two fingers", "Tap with keys"]);
      await press("Close the menu");
      await press("Pause");
      expect(sent().at(-1), "nothing is lost, so nobody is asked").toEqual({ t: "end" });
    });

    it("Escape twice brings the keys back to the page, and the phone gets the first one", async () => {
      size(1280, 800);
      begins();
      await show();
      await act(async () => Socket.all[0]!.onopen!());
      await picture();
      const canvas = screen.getByRole("application");
      const escape = (timeStamp: number) => {
        const e = new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true });
        Object.defineProperty(e, "timeStamp", { value: timeStamp });
        fireEvent(canvas, e);
      };
      const keys = () => sent().filter((m) => m.t === "key").length;
      escape(1_000);
      escape(3_000);
      expect(keys(), "two that are apart are for the phone").toBe(2);
      expect(canvas).toHaveFocus();
      escape(3_300);
      expect(keys()).toBe(2);
      expect(canvas).not.toHaveFocus();
      expect(document.activeElement).toHaveAttribute("data-out");
    });

    it("a mobile keeps the picture as large as it can be, and only what is left holds a line", async () => {
      mobile();
      begins();
      more = { cost: COST };
      await show();
      await picture();
      expect(screen.getByRole("button", { name: "Menu" })).toBeVisible();
      expect(document.querySelector(".thin")).toBeNull();
      // He turns the phone, and holds his own upright: there is room below.
      await say({ t: "hello", width: 400, height: 200, codec: "jpeg", device: "Android phone", platform: "android" });
      await waitFor(() => expect(screen.queryByRole("button", { name: "Menu" })).toBeNull());
      const line = document.querySelector<HTMLElement>(".thin")!;
      expect(line).toHaveTextContent(/3\.5 GRID so far23 left/);
      expect(within(line).getAllByRole("button").map((b) => b.textContent)).toEqual(["More", "Pause"]);
      await press("More");
      expect(within(screen.getByRole("dialog", { name: "For Ada" })).getByRole("button", { name: "Pause" })).toBeVisible();
    });
  });

  describe("that he has just paid for", () => {
    const topup = (state: string, more: object = {}) => ({ id: TOPUP, units: 25, amount: String(25 * GRID), price: 200, currency: "USD", state, added: state === "added" ? String(25 * GRID) : "0", taken_back: "0", created_at: "2026-12-26T00:00:00Z", ...more });
    beforeEach(() => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      markPaid({ topup: TOPUP, phone: ID, workspace: WORKSPACE });
    });
    it("opens by itself as soon as the payment has arrived, and not before", async () => {
      shop = sells(topup("checking"));
      await show();
      expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("For Ada opens when your GRID are here.");
      expect(screen.getAllByText("Your GRID arrive")[0]).toBeVisible();
      await later(9_000);
      expect(opened()).toBe(0);
      shop = sells(topup("added"));
      await later(3_000);
      expect(opened()).toBe(1);
      expect(screen.getAllByText("Your 25 GRID are here")[0]).toBeVisible();
      expect(paidFor(ID), "once").toBeUndefined();
    });
    it("says that nothing was charged when he has not paid, and opens nothing", async () => {
      shop = sells(topup("given_up"));
      await show();
      await later(100);
      expect(screen.getByText(/^You did not pay, and nothing was charged\./)).toBeVisible();
      expect(screen.getByRole("button", { name: "Open it" })).toBeEnabled();
      expect(opened()).toBe(0);
    });
    it("lets him go on paying when he has come back without, and still opens when it arrives", async () => {
      shop = sells(topup("waiting", { pay_at: "https://pay.example/1" }));
      await show();
      await later(13_000);
      expect(screen.getByRole("heading", { name: "Your payment is not here yet." })).toBeVisible();
      expect(screen.getByRole("link", { name: "Go on paying" })).toHaveAttribute("href", "https://pay.example/1");
      shop = sells(topup("added"));
      await later(3_000);
      expect(opened()).toBe(1);
    });
    const waits = () => sells(topup("waiting", { pay_at: "https://pay.example/1" }));
    it("still leads him into the phone when he goes on paying and comes back a second time", async () => {
      shop = waits();
      await show();
      await later(13_000);
      expect(localStorage.getItem("iogrid-pays-for-phone")).toBeNull();
      fireEvent.click(screen.getByRole("link", { name: "Go on paying" }));
      expect(takeWish(TOPUP)).toMatchObject({ phone: ID, workspace: WORKSPACE });
    });
    it("says so many GRID as have arrived, and not as many as were ordered", async () => {
      shop = sells(topup("added", { added: String(20 * GRID) }));
      await show();
      await later(100);
      expect(screen.getAllByText("Your 20 GRID are here")[0]).toBeVisible();
    });
    it("opens at once by his own press, whatever became of the payment", async () => {
      shop = waits();
      begins();
      await show();
      expect(opened()).toBe(1);
      expect(paidFor(ID), "the payment does not open it once more").toBeUndefined();
    });
    it("waits for the payment after his press when he has no GRID yet, and offers no second purchase", async () => {
      shop = waits();
      begins();
      refused["POST /open"] = [402, "no_credit"];
      await show();
      expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("For Ada opens when your GRID are here.");
      delete refused["POST /open"];
      shop = sells(topup("added"));
      await later(3_000);
      expect(opened()).toBe(2);
      expect(screen.getAllByText("Your 25 GRID are here")[0]).toBeVisible();
    });
    it("opens nothing by itself hours later", async () => {
      shop = waits();
      await show();
      await later(13_000);
      cleanup(); // the logo, "Back", another address
      await later(6 * 3_600_000);
      shop = sells(topup("added"));
      await show();
      await later(4_000);
      expect(opened()).toBe(0);
      expect(screen.getByRole("button", { name: "Open it" })).toBeEnabled();
    });
    it("stops waiting after an hour on a page that nobody closes", async () => {
      shop = waits();
      await show();
      await later(61 * 60_000);
      shop = sells(topup("added"));
      await later(10_000);
      expect(opened()).toBe(0);
      expect(screen.getByRole("button", { name: "Open it" })).toBeEnabled();
    });
    it("leads to the sign-in, and still waits when he comes back from there", async () => {
      const assign = vi.fn();
      vi.stubGlobal("location", { ...window.location, assign, pathname: `/phone/${ID}`, search: `?workspace=${WORKSPACE}` });
      refused["GET /"] = refused["GET /api/v1/customer/billing/topups"] = [401, "unauthenticated"];
      await show();
      expect(assign).toHaveBeenCalledWith(expect.stringContaining(encodeURIComponent(`/phone/${ID}?workspace=${WORKSPACE}`)));
      expect(paidFor(ID)).toBeDefined();
    });
    it("is not waited for by somebody else on the same browser", async () => {
      refused["GET /"] = [404, "not_found"];
      refused["GET /api/v1/customer/billing/topups"] = [403, "not_a_member"];
      await show();
      await later(20_000);
      expect(opened()).toBe(0);
      expect(screen.getByRole("heading", { level: 1 })).not.toHaveTextContent("when your GRID are here");
      expect(paidFor(ID)).toBeUndefined();
    });
    it.each(["taken_back", "closed"])("does not say that he has not paid when the payment is %s", async (state) => {
      shop = sells(topup(state));
      await show();
      await later(100);
      expect(screen.getByText("Your balance says what became of your payment.")).toBeVisible();
      expect(screen.getByRole("link", { name: "Look at my balance" })).toHaveAttribute("href", `/balance?workspace=${WORKSPACE}`);
      expect(document.body).not.toHaveTextContent(/nothing was charged/);
      expect(opened()).toBe(0);
    });
    it("can be bought for once more after \"Back\" from the page of Ping", async () => {
      sessionStorage.clear();
      shop = sells();
      more = { cost: { price_per_minute: "500000000", low_price_per_minute: "10000000", first_minutes: 20, first_minutes_left: 20, minutes: 0, storage_per_day: "0", storage_gb: 0, gb_day: "100000000" } };
      const assign = vi.fn();
      vi.stubGlobal("location", { ...window.location, assign, pathname: `/phone/${ID}`, search: "" });
      await show();
      const buy = screen.getByRole("button", { name: "Buy for 2 dollars and open it" });
      const ordered = () => fetched.mock.calls.filter(([url, init]) => init?.method === "POST" && url.includes("/topups")).map(([, init]) => (JSON.parse(String(init!.body)) as { id: string }).id);
      fireEvent.click(buy);
      fireEvent.click(buy);
      await later(50);
      expect(assign).toHaveBeenCalledTimes(1);
      expect(ordered(), "two presses are one purchase").toHaveLength(1);
      expect(buy).toHaveAttribute("aria-busy", "true");
      await act(async () => void window.dispatchEvent(Object.assign(new Event("pageshow"), { persisted: true })));
      expect(buy).not.toHaveAttribute("aria-busy");
      fireEvent.click(buy);
      await later(50);
      const [first, again] = ordered();
      expect(again, "and so is a third one").toBe(first);
    });
    it("never pays for another phone by it", async () => {
      markPaid({ topup: TOPUP, phone: "b".repeat(32), workspace: WORKSPACE });
      shop = sells(topup("added"));
      await show();
      await later(4_000);
      expect(opened()).toBe(0);
      expect(screen.getByRole("button", { name: "Open it" })).toBeEnabled();
    });
  });

  describe("does nothing by a press that was meant for what stood there before", () => {
    const ends = () => Socket.all.flatMap((s) => s.sent).filter((m) => m.t === "end").length;
    const inLine = async () => {
      await act(async () => Socket.all.at(-1)!.onopen!());
      await say({ t: "demo", ...demo, state: "waiting", place: 3, waited_seconds: 5 });
    };

    it("\"Open it\" twice does not give up his place in the line", async () => {
      await show();
      await press("Open it");
      await inLine();
      await tooSoon("Stop waiting");
      expect(ends()).toBe(0);
      await press("Stop waiting");
      expect(ends()).toBe(1);
    });

    it("\"Open it\" twice does not throw away what its Mac has not saved yet", async () => {
      const at = "2026-12-25T10:00:00Z";
      more = { keeps_data: true, data: { version: 7, saved_at: at }, last: { at, reason: "device_lost" } };
      await show();
      refused["POST /open"] = [409, "saving"];
      state = "saving";
      await press("Open it");
      delete refused["POST /open"];
      const now = `Do not wait, open it as ${when(at)}`;
      await tooSoon(now);
      expect(chosen()).toEqual([undefined]);
      await press(now);
      expect(chosen()).toEqual([undefined, { now: true }]);
    });

    it("\"Stop waiting\" twice does not open it again", async () => {
      more = { keeps_data: true };
      begins();
      await show();
      await inLine();
      await press("Stop waiting");
      state = "paused";
      await say({ t: "demo", ...demo, state: "ended", reason: "ended_by_visitor" });
      await tooSoon("Open it again");
      expect(opened()).toBe(1);
      await press("Open it again");
      expect(opened()).toBe(2);
    });

    it("\"Pause\" twice does not close one for one time, which is gone then", async () => {
      stays = false;
      begins();
      await show();
      await act(async () => Socket.all.at(-1)!.onopen!());
      await picture();
      await press("Pause");
      await tooSoon("Pause it");
      expect(screen.getByRole("dialog", { name: "Pause For Ada?" })).toHaveTextContent("It was made for one time, so it goes for good.");
      expect(ends()).toBe(0);
      await press("Pause it");
      expect(ends()).toBe(1);
    });
  });

  describe("before the picture, on a mobile", () => {
    const back = () =>
      act(async () => {
        window.history.replaceState(null, "");
        window.dispatchEvent(new PopStateEvent("popstate"));
      });
    const ends = () => Socket.all.flatMap((s) => s.sent).filter((m) => m.t === "end").length;
    beforeEach(mobile);
    afterEach(async () => {
      cleanup(); // the page takes its own entry out of the history, and that is heard a little later
      await new Promise((r) => setTimeout(r, 50));
    });

    it("offers one mail when nothing connected can open it, and only where mails leave", async () => {
      const none = { t: "demo", ...demo, state: "waiting", place: 1, machine: true, none_can: true };
      const offer = () => screen.queryByRole("button", { name: "Write me a mail when it opens" });
      const asked = () => fetched.mock.calls.filter(([url, init]) => init?.method === "POST" && url.includes(`${PLACE}/tell?`)).length;
      begins();
      await show();
      await say(none);
      expect(offer(), "nobody would write it").toBeNull();
      cleanup();
      mails = true;
      try {
        begins();
        await show();
        await say({ ...none, none_can: undefined, waited_seconds: 20 });
        expect(offer(), "he is in the line").toBeNull();
        await say(none);
        refused = { [`POST /tell`]: [503, "away"] };
        await press("Write me a mail when it opens");
        expect(screen.getByText("That did not work. Try it again.")).toBeVisible();
        refused = {};
        await press("Write me a mail when it opens");
        expect(screen.getByText("We write you one mail when it opens.")).toBeVisible();
        expect(offer(), "one mail, once").toBeNull();
        expect(asked()).toBe(2);
        cleanup();
        begins();
        await show();
        await say({ ...none, tells: true });
        expect(screen.getByText("Whoever asked for it gets one mail when it opens."), "in another window, or a colleague").toBeVisible();
      } finally {
        mails = false;
      }
    });

    it.each<[string, object, boolean, string, string, string]>([
      ["his place in the line", { state: "waiting", place: 3 }, true, "Stop waiting?", "You lose your place in the line.", "Stop waiting"],
      ["an order that nothing connected can run", { state: "waiting", place: 1, none_can: true }, true, "Stop waiting?", "Then it does not open by itself.", "Stop waiting"],
      ["one for one time", { state: "waiting", place: 3 }, false, "Stop waiting?", "You lose your place in the line. It was made for one time, so it goes for good. Its app is still here.", "Stop waiting"],
      ["one that starts", { state: "starting" }, true, "Stop it?", "Then it does not open now.", "Stop"],
    ])("one step back asks before it ends %s", async (_, now, kept, title, text, yes) => {
      stays = kept;
      more = { keeps_data: true };
      begins();
      await show();
      await act(async () => Socket.all.at(-1)!.onopen!());
      await say({ t: "demo", ...demo, ...now });
      await back();
      expect(ends()).toBe(0);
      const asks = screen.getByRole("dialog", { name: title });
      expect(asks).toHaveTextContent(text);
      await back(); // once more: it goes, and nothing else happens
      expect(screen.queryByRole("dialog", { name: title })).toBeNull();
      expect(ends()).toBe(0);
      await back();
      const button = within(screen.getByRole("dialog", { name: title })).getByRole("button", { name: yes });
      await settles(button);
      fireEvent.click(button);
      await act(async () => {});
      expect(ends()).toBe(1);
    });
  });

  describe("that is a whole one", () => {
    beforeEach(mobile);
    const HERS = { buttons: ["back", "home"] };
    const pressed = () => Socket.all.at(-1)!.sent.filter((m) => m.t === "button");
    const entries = () => [...screen.getByRole("dialog", { name: "For Ada" }).querySelectorAll("button")].map((b) => b.textContent);

    it("has its name over it, not that of one of its apps", async () => {
      more = { apps: [{ id: "1", app: "Shop", build_id: "b", artifact: "a" }, { id: "2", app: "Notes", build_id: "c", artifact: "a" }] };
      begins();
      await show();
      expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("until For Ada opens");
      await say({ t: "demo", ...demo });
      await say({ t: "state", state: "installing" });
      expect(screen.getAllByText("Your things go back on it.")[0]).toBeInTheDocument();
      await say({ t: "state", state: "launching" });
      expect(screen.getAllByText("Your phone is opening.")[0], "no app opens by itself").toBeInTheDocument();
      expect(screen.getAllByRole("listitem").map((li) => li.textContent)).toEqual(["A Mac takes your phone, done", "The phone starts, done", "Your things go back on it, done", "It opens, now"]);
      await picture(HERS);
      expect(screen.getAllByText("Your phone is opening."), "over the picture, and for a screen reader").toHaveLength(2);
      await say({ t: "state", state: "running" });
      expect(screen.queryByText("Your phone is opening.")).toBeNull();
      expect(screen.getByText("For Ada is running.")).toBeInTheDocument();
      expect(screen.getByRole("application", { name: "Screen of For Ada" })).toBeVisible();
      expect(document.title).toMatch(/^For Ada is ready/);
      expect(document.body).not.toHaveTextContent("Shop");
    });

    it("has the buttons that its hello names, and none that starts an app again", async () => {
      begins();
      await show();
      await picture(HERS);
      await press("Menu");
      expect(entries().slice(0, 4)).toEqual(["", "Home", "Back", "Turn"]);
      expect(screen.queryByRole("button", { name: "Restart app" })).toBeNull();
      await press("Home");
      await press("Menu");
      await press("Back");
      expect(pressed()).toEqual([{ t: "button", name: "home" }, { t: "button", name: "back" }]);
      expect(screen.getByRole("application"), "the keys go to the phone").toHaveFocus();
    });

    it("says plainly what helps when its lock cannot be opened any more, and only to its owner", async () => {
      begins();
      await show();
      await picture(HERS);
      await press("Menu");
      expect(screen.getByText(/^Have you set a screen lock and forgotten how to open it\? .* Only one thing helps: delete it on the page with all your phones, and make a new one\.$/)).toBeInTheDocument();
      cleanup();
      begins();
      await show();
      await picture();
      await press("Menu");
      expect(screen.queryByText(/screen lock/), "a phone of a visitor has none").toBeNull();
    });

    it("an iPhone has no way back, and a button of tomorrow is not shown", async () => {
      begins();
      await show();
      await picture({ platform: "ios", device: "iPhone", buttons: ["home", "wings"] });
      await press("Menu");
      expect(entries().slice(0, 3)).toEqual(["", "Home", "Turn"]);
      expect(document.body).not.toHaveTextContent("wings");
      expect(screen.queryByText(/screen lock/)).toBeNull();
    });

    it("a link is for one of its apps", async () => {
      begins();
      await show();
      await picture(HERS);
      await press("Menu");
      await press("Open link");
      fireEvent.input(screen.getByRole("textbox", { name: /^A link of one of your apps/ }), { target: { value: "example://connect" } });
      await press("Open the link");
      expect(Socket.all.at(-1)!.sent.at(-1)).toMatchObject({ t: "link", id: 1, link: "example://connect" });
      await say({ t: "link", id: 1, is: "not_of_this_app" });
      expect(screen.getByText(/^No app on this phone opens this link\./)).toBeVisible();
      await press("Change the link");
      await press("Open the link");
      await say({ t: "link", id: 2, is: "failed" });
      expect(screen.getByText("The phone could not open the link. If it is locked, unlock it first. Then please try it again.")).toBeVisible();
    });

    it("opens a web page too, when it says that it can", async () => {
      begins();
      await show();
      await picture({ ...HERS, browser: true });
      const links = () => Socket.all.at(-1)!.sent.flatMap((m) => (m.t === "link" ? [m.link] : []));
      const opens = async (typed: string) => {
        await press("Menu");
        expect(screen.getByRole("button", { name: "Open link" })).toHaveAccessibleDescription("A web page, or a link of one of your apps.");
        await press("Open link");
        const field = screen.getByRole("textbox", { name: "The address of a web page, or a link of one of your apps. It is sent to the phone and not kept." });
        fireEvent.input(field, { target: { value: typed } });
        await press("Open the link");
        return field;
      };
      for (const [typed, link] of [
        ["https://example.org/a?b=c%20d#e", "https://example.org/a?b=c%20d#e"],
        [" example.org\n", "https://example.org/"],
        ["HTTP://Example.org:8080/a b", "http://example.org:8080/a%20b"],
        ["www.example.org:8080/?q=é", "https://www.example.org:8080/?q=%C3%A9"],
        ["bücher.example/neu", "https://xn--bcher-kva.example/neu"],
        ["example://connect?to=example.org", "example://connect?to=example.org"],
        ["com.example.shop:/back?code=1", "com.example.shop:/back?code=1"],
      ]) {
        await opens(typed!);
        expect(links().at(-1), typed).toBe(link);
      }
      const before = links().length;
      for (const [typed, why] of [
        ["hello", /^This is no address and no link\. An address looks like example\.org/],
        ["ada@example.org", /^This is no address and no link\./],
        ["https://", /^This address is not complete\. It looks like this: https:\/\/example\.org$/],
        [`example.org/${"a".repeat(2048)}`, /^This link is too long\./],
      ] as const) {
        const field = await opens(typed);
        expect(field).toHaveAccessibleDescription(why);
        await press("Close without a link");
      }
      expect(links()).toHaveLength(before);
    });

    it("a phone of before refuses the address of a web page, in the words of before", async () => {
      begins();
      await show();
      await picture(HERS);
      await press("Menu");
      await press("Open link");
      const field = screen.getByRole("textbox", { name: /^A link of one of your apps/ });
      for (const [typed, why] of [["https://example.org", /^This is the address of a web page\. Only links of the app itself work here/], ["example.org", /^A link of an app begins with its own word and a colon/]] as const) {
        fireEvent.input(field, { target: { value: typed } });
        await press("Open the link");
        expect(field).toHaveAccessibleDescription(why);
      }
      expect(Socket.all.at(-1)!.sent.filter((m) => m.t === "link")).toEqual([]);
    });

    it("gets no press while it cannot be reached", async () => {
      begins();
      await show();
      await picture(HERS);
      await say({ t: "state", state: "reconnecting" });
      await press("Menu");
      expect(screen.getByRole("button", { name: "Home" })).toBeDisabled();
    });

    it("without the word of its hello it is the one of a visitor: one app, as before", async () => {
      begins();
      await show();
      await picture();
      await press("Menu");
      expect(entries().slice(0, 8)).toEqual(["", "Back", "Turn", "Keyboard", "Paste", "Open link", "Restart app", "More"]);
    });

    it("a hello that makes no sense is none", async () => {
      begins();
      await show();
      await picture({ buttons: "home" });
      expect(screen.queryByRole("button", { name: "Menu" })).toBeNull();
    });
  });

  describe("that is temporary", () => {
    beforeEach(() => {
      stays = false;
      window.name = `iogrid-phone-${ID}`;
      begins();
    });

    it("says before and after that it goes for good", async () => {
      await show();
      await act(async () => Socket.all[0]!.onopen!());
      await picture();
      await press("Pause");
      expect(screen.getByText("It was made for one time, so it goes for good. Its app is still here.")).toBeInTheDocument();
      await press("Pause it");
      await say({ t: "demo", ...demo, state: "ended", reason: "ended_by_visitor" });
      expect(screen.getByRole("heading", { name: "This phone was made for one time and is gone." })).toHaveFocus();
      expect(screen.getByText("Its app is still here.")).toBeVisible();
      expect(screen.queryByRole("button", { name: "Open it again" })).toBeNull();
      expect(closed, "he has to read it").not.toHaveBeenCalled();
    });

    it("does not offer to open it again when the GRID are used up", async () => {
      await show();
      await say({ t: "demo", ...demo, state: "ended", reason: "no_credit" });
      expect(screen.getByRole("heading", { name: "Your GRID are used up." })).toHaveFocus();
      expect(screen.getByText("This phone was made for one time and is gone. Its app is still here.")).toBeVisible();
      expect(screen.getByRole("link", { name: "Buy GRID" })).toBeVisible();
      expect(screen.queryByRole("button", { name: "Open it again" })).toBeNull();
    });

    it("says nothing of an app when it has none", async () => {
      more = { app: "", apps: [], last: undefined };
      await show();
      await act(async () => Socket.all[0]!.onopen!());
      expect(screen.getAllByRole("listitem").map((li) => li.textContent)).toContain("It gets ready");
      await picture();
      await press("Pause");
      expect(screen.getByText("It was made for one time, so it goes for good.")).toBeInTheDocument();
      await press("Pause it");
      await say({ t: "demo", ...demo, app: "", state: "ended", reason: "ended_by_visitor" });
      expect(screen.getByRole("heading", { name: "This phone was made for one time and is gone." })).toHaveFocus();
      expect(screen.getByText("You can make a new one at any time.")).toBeVisible();
    });

    it("does not say that its app is still here when the file of that is gone", async () => {
      await show();
      await say({ t: "demo", ...demo, state: "ended", reason: "app_gone" });
      expect(screen.getByRole("heading", { name: "An app is missing." })).toHaveFocus();
      expect(screen.getByText("We do not have the file of Shop any more, so For Ada did not open. It cost you nothing, and it is gone: make a new phone with your app.")).toBeVisible();
      expect(document.body).not.toHaveTextContent("still here");
      expect(screen.queryByRole("button", { name: "Open it again" })).toBeNull();
    });
  });

  it("says that it is deleted, not that it is paused", async () => {
    window.name = `iogrid-phone-${ID}`;
    begins();
    await show();
    await picture();
    state = "deleted";
    await say({ t: "demo", ...demo, state: "ended", reason: "paused" });
    expect(screen.getByRole("heading", { name: "This phone is deleted." })).toHaveFocus();
    expect(screen.getByText("You can bring it back for 7 days, on the page with your phones.")).toBeVisible();
    expect(screen.queryByRole("button", { name: "Open it again" })).toBeNull();
    expect(closed, "he has to read it").not.toHaveBeenCalled();
  });

  it("speaks to its owner also while the phone cannot be reached, and until his pause is heard", async () => {
    more = { keeps_data: true };
    begins();
    await show();
    await act(async () => Socket.all[0]!.onopen!());
    await say({ t: "demo", ...demo, state: "running" });
    await say({ t: "state", state: "away" });
    const all = [document.body.textContent];
    expect(screen.getAllByRole("status")[0]).toHaveTextContent(/lost its connection\. The phone goes on by itself, .* You can wait, or pause it and open it on another Mac, as it was saved last\.$/);
    await picture();
    await say({ t: "state", state: "away" });
    expect(screen.getAllByText(/ You can wait, or pause it and open it on another Mac/), "over the picture, and for a screen reader").toHaveLength(2);
    vi.useFakeTimers();
    await press("Pause it");
    all.push(document.body.textContent);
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
    expect(screen.getAllByRole("status")[0]).toHaveTextContent(words);
    expect(screen.getAllByRole("status")[0]!.textContent!.endsWith(words)).toBe(true);
  });

  it("goes on with a pause that nobody has heard, after a reload, and not after a new Open", async () => {
    begins();
    await show();
    await say({ t: "demo", ...demo, state: "waiting", place: 2 });
    expect(document.title).toMatch(/^Waiting for a Mac/);
    await press("Stop waiting");
    expect(document.title).toMatch(/^Pausing the phone/);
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

  it("is paused at once, and says that it is", async () => {
    more = { keeps_data: true };
    begins();
    await show();
    await act(async () => Socket.all[0]!.onopen!());
    await picture();
    await press("Pause");
    expect(Socket.all[0]!.sent.at(-1)).toEqual({ t: "end" });
    await say({ t: "demo", ...demo, state: "ended", reason: "ended_by_visitor" });
    expect(screen.getByRole("heading", { name: "For Ada is paused." })).toHaveFocus();
    expect(screen.getByText("Its minutes cost nothing now. Its apps and their files stay, open apps are closed.")).toBeVisible();
    expect(screen.getByRole("link", { name: "My phones" })).toHaveAttribute("href", `/phones?workspace=${WORKSPACE}`);
    expect(closed).not.toHaveBeenCalled();
    await press("Open it again");
    expect(opened()).toBe(2);
  });

  it.each<[Partial<Phone>, string]>([
    [{ keeps_data: false }, "Its minutes cost nothing then. What you do on it is not kept: each time you open it, it starts fresh."],
    [{ stays: false }, "It was made for one time, so it goes for good. Its app is still here."],
  ])("is paused only after a question where something is gone by it: %j", async (part, words) => {
    more = part;
    begins();
    await show();
    await act(async () => Socket.all[0]!.onopen!());
    await picture();
    await press("Pause");
    expect(screen.getByRole("dialog", { name: "Pause For Ada?" })).toHaveTextContent(words);
    expect(Socket.all[0]!.sent.map((m) => m.t)).not.toContain("end");
    await press("Keep it open");
    expect(screen.getByRole("application")).toHaveFocus();
    await press("Pause");
    await press("Pause it");
    expect(Socket.all[0]!.sent.at(-1)).toEqual({ t: "end" });
  });

  describe("without a network", () => {
    const CUT = OWNER.cut;
    const network = (is: "offline" | "online") => act(async () => void window.dispatchEvent(new Event(is)));
    const back = async () => {
      await network("online");
      await act(async () => Socket.all.at(-1)!.onopen!());
      await say({ t: "demo", ...demo, state: "running" });
    };
    const cut = () => waitFor(() => expect(screen.getAllByText(CUT)[0]).toBeVisible(), { timeout: 2500 });
    const tap = () => {
      const canvas = screen.getByRole("application");
      for (const what of ["down", "up"]) fireEvent(canvas, new MouseEvent(`pointer${what}`, { button: 0, clientX: 50, clientY: 100, bubbles: true }));
    };
    const touches = () => Socket.all.flatMap((s) => s.sent).filter((m) => m.t === "touch").length;
    beforeEach(async () => {
      more = { keeps_data: true };
      begins();
      await show();
      await act(async () => Socket.all[0]!.onopen!());
      await picture();
      expect(document.title).toMatch(/is ready/);
    });

    it("says that the phone goes on and costs, takes nothing, and is back by itself", async () => {
      await press("More");
      await press("Keyboard");
      await network("offline");
      tap();
      expect(touches(), "it would arrive much later").toBe(0);
      await cut();
      expect(document.title).toMatch(/^No connection/);
      expect(screen.getAllByRole("status")[0]).toHaveTextContent(CUT);
      expect(CUT).toBe("No connection. Your phone stays open and goes on costing.");
      expect(screen.getByRole("textbox")).toHaveAttribute("readonly");
      await back();
      expect(screen.queryByText(CUT)).toBeNull();
      expect(document.title).toMatch(/is ready/);
      expect(screen.getByRole("textbox")).not.toHaveAttribute("readonly");
      tap();
      expect(touches()).toBe(2);
    });

    it("does not speak about a moment", async () => {
      await network("offline");
      await back();
      await new Promise((r) => setTimeout(r, 1200));
      expect(screen.queryByText(CUT)).toBeNull();
      expect(document.title).toMatch(/is ready/);
    });

    it("keeps the wish to pause, says that it is not heard yet, and sends it when there is a line", { timeout: 15_000 }, async () => {
      await network("offline");
      await cut();
      await press("Pause it");
      expect(screen.queryByText(CUT)).toBeNull();
      expect(screen.getAllByText(OWNER.ending.now)[0]).toBeVisible();
      await waitFor(() => expect(screen.getAllByText(OWNER.ending.noService)[0]).toBeVisible(), { timeout: 4000 });
      expect(screen.queryByRole("button", { name: "Pause it" })).toBeNull();
      await back();
      expect(Socket.all.at(-1)!.sent.at(-1)).toEqual({ t: "end" });
    });
  });

  it.each([
    ["in the window itself", "ended_by_visitor", false],
    ["on the page with all phones", "paused", true],
  ])("closes its own window when it is paused %s", async (_, reason, onTheOtherPage) => {
    window.name = `iogrid-phone-${ID}`;
    begins();
    await show();
    await picture();
    if (onTheOtherPage) pausesHere(ID);
    await say({ t: "demo", ...demo, state: "ended", reason });
    await waitFor(() => expect(closed).toHaveBeenCalledOnce());
  });

  it("leaves its own window with a word when it is paused on another device", async () => {
    pausesHere(ID); // the last time, and that is over
    window.name = `iogrid-phone-${ID}`;
    begins();
    await show();
    await picture();
    await say({ t: "demo", ...demo, state: "ended", reason: "paused" });
    expect(screen.getByRole("heading", { name: "For Ada is paused." })).toHaveFocus();
    expect(closed).not.toHaveBeenCalled();
  });

  it("has the name that its owner gave it, not the one of its app", async () => {
    begins();
    await show();
    await say({ t: "demo", ...demo, state: "waiting", place: 1 });
    expect(screen.getByRole("heading", { name: "until For Ada opens" })).toBeVisible();
    expect(document.title).toMatch(/^Waiting for a Mac/);
    await picture();
    expect(document.title).toMatch(/^For Ada is ready/);
  });

  it.each([
    ["no_credit", "Your GRID are used up.", true],
    ["device_lost", "The Mac under it went away.", false],
    ["moving", "The Mac under it went away.", false],
    ["start_failed", "For Ada did not open.", false],
    ["no_room", "There is no room to open it.", false],
    ["app_gone", "An app is missing.", false],
    ["no_machine", "No Mac is free right now.", false],
    ["left", "You lost your place.", false],
    ["a_new_word", "For Ada has stopped.", false],
  ])("says why it has stopped: %s", async (reason, title, buys) => {
    window.name = `iogrid-phone-${ID}`;
    begins();
    await show();
    await say({ t: "demo", ...demo, state: "ended", reason });
    expect(screen.getByRole("heading", { name: title })).toHaveFocus();
    expect(closed, "he has to read it").not.toHaveBeenCalled();
    const link = screen.queryByRole("link", { name: "Buy GRID" });
    if (buys) expect(link).toHaveAttribute("href", `/balance?workspace=${WORKSPACE}`);
    else expect(link).toBeNull();
    // With a missing app it would end the same way again: first he has to bring that.
    if (reason === "app_gone") {
      expect(screen.queryByRole("button", { name: /again/ })).toBeNull();
      expect(screen.getByRole("link", { name: "Bring the app again" })).toHaveAttribute("href", `/phones/${ID}?workspace=${WORKSPACE}&bring=1`);
    } else expect(screen.getByRole("button", { name: buys || reason === "moving" ? "Open it again" : "Try again" })).toBeEnabled();
    await press("Close this window");
    expect(closed).toHaveBeenCalledOnce();
  });

  it("without GRID his press at the door pays, and does not ask first for what is refused", async () => {
    shop = sells();
    more = { cost: { price_per_minute: "500000000", low_price_per_minute: "10000000", first_minutes: 20, first_minutes_left: 20, minutes: 0, storage_per_day: "0", storage_gb: 0, gb_day: "100000000" } };
    await show();
    expect(await screen.findByRole("button", { name: "Buy for 2 dollars and open it" })).toBeVisible();
    expect(screen.queryByRole("button", { name: "Open it" })).toBeNull();
    expect(opened()).toBe(0);
  });

  it("with no GRID left one press pays, and then it goes on", async () => {
    shop = sells();
    const assigned = vi.fn();
    vi.stubGlobal("location", { ...window.location, assign: assigned, pathname: `/phone/${ID}`, search: "" });
    refused["POST /open"] = [402, "no_credit"];
    begins();
    await show();
    expect(await screen.findByRole("heading", { name: "Your GRID are used up." })).toHaveFocus();
    expect(await screen.findByRole("button", { name: "Buy 25 GRID, and it goes on" })).toBeVisible();
    // He may have bought them in another place.
    expect(screen.getByRole("button", { name: "Open it again" })).toBeEnabled();
  });

  it.each([
    [404, "not_found", "This phone was made for one time and is gone.", "The apps that you have brought are still here.", false],
    [409, "phone_deleted", "This phone is deleted.", "You can bring it back for 7 days, on the page with your phones.", false],
    [503, "busy", "No Mac is free right now.", "All of them are busy. It cost you nothing.", true],
    [409, "too_many_for_workspace", "For Ada does not open.", "You have as many phones open as you can have at a time. Pause one, then this one opens.", true],
    [403, "iphone_not_open", "iPhones are not open for your account yet.", "We open them for a few people at a time, because few Macs have the room. Android works today.", false],
    [500, "internal", "For Ada does not open.", "That did not work. Try it once more.", true],
  ])("says why it does not open: %i %s", async (status, code, title, text, again) => {
    refused["POST /open"] = [status, code];
    begins();
    await show();
    expect(screen.getByRole("heading", { name: code === "too_many_for_workspace" || code === "internal" ? /does not open\.$/ : title })).toHaveFocus();
    expect(screen.getByText(text)).toBeVisible();
    expect(screen.queryAllByRole("button", { name: "Try again" })).toHaveLength(again ? 1 : 0);
  });

  const data = { version: 7, saved_at: new Date(Date.now() - 1_000).toISOString() };
  const before = { version: 6, saved_at: new Date(Date.now() - 86_400_000).toISOString() };

  it("waits until all is saved, and then opens by itself", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    refused["POST /open"] = [409, "saving"];
    state = "saving";
    begins();
    await show();
    expect(screen.getByText("What you did last is being saved. Then it opens by itself.")).toBeVisible();
    expect(screen.getByRole("progressbar")).toBeVisible();
    await later(40_000);
    expect(opened(), "it only looks").toBe(1);
    expect(screen.queryByRole("button", { name: /open/i }), "a usual save takes that long").toBeNull();
    refused = {};
    state = "paused";
    await later(3_000);
    expect(chosen()).toEqual([undefined, undefined]);
    expect(Socket.all).toHaveLength(1);
  });

  it("does not open an older version by itself when that save did not work", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    refused["POST /open"] = [409, "saving"];
    state = "saving";
    begins();
    await show();
    refused = {};
    state = "paused";
    more = { keeps_data: true, data: before, trouble: "cut_off" };
    await later(3_000);
    expect(document.body).toHaveTextContent(`It opens as it was ${when(before.saved_at)}. Anything you did after that is lost: the Mac stopped before it could save it.`);
    await later(10_000);
    expect(opened(), "he has not said yes").toBe(1);
    await press("Open it");
    expect(opened()).toBe(2);
  });

  // What a day is called is asked when the test runs, as the page does. When the file is loaded it can be the day before.
  const asSaved = (): string => `Do not wait, open it as ${when(data.saved_at)}`;
  const fresh = (): string => "Do not wait, open it fresh";
  it.each([
    ["the save takes long", { data }, 45_000, asSaved],
    ["its Mac has gone", { data, last: { at: data.saved_at, reason: "device_lost" } }, 0, asSaved],
    ["he has paused it, and its Mac had no line", { data, last: { at: data.saved_at, reason: "ended_by_visitor", away: true } }, 0, asSaved],
    ["nothing is saved yet", { last: { at: data.saved_at, reason: "device_lost" } }, 0, fresh],
  ])("lets him go on without the last save, and says what that costs: %s", async (_, part, ms, words) => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    refused["POST /open"] = [409, "saving"];
    state = "saving";
    const until = new Date(Date.now() + 1_000).toISOString();
    more = { ...part, saves_until: until };
    begins();
    await show();
    await later(ms);
    const button = words();
    expect(screen.queryAllByText(/is being saved/).length === 0, "nobody knows that of a Mac that has gone").toBe(ms === 0);
    expect(screen.getByRole("button", { name: button })).toHaveAccessibleDescription("If you do not wait, everything that the Mac has not saved yet is lost.");
    if (ms === 0) expect(screen.getByText(new RegExp(`We wait for it until ${clock(until)}\\.`))).toBeVisible();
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
    expect(screen.getByText(/anything you did after that is lost then/)).toBeVisible();
    await press("Try once more");
    expect(chosen().at(-1)).toEqual({ version: 7 });
    refused = {};
    await press(`Open it as it was ${when(before.saved_at)}`);
    expect(chosen().at(-1)).toEqual({ version: 6 });
    expect(Socket.all).toHaveLength(1);
  });

  it("does not offer an older one that is not there", async () => {
    refused["POST /open"] = [409, "data_unreadable"];
    more = { data, trouble: "unreadable" };
    begins();
    await show();
    expect(screen.getByText(/there is nothing older/)).toBeVisible();
    expect(screen.queryByRole("button", { name: /Open it as it was/ })).toBeNull();
    expect(screen.getByRole("button", { name: "Try once more" })).toBeEnabled();
  });

  it("says after the end what is saved, as soon as that is known", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    more = { keeps_data: true, data: before };
    begins();
    await show();
    await picture();
    state = "saving";
    await say({ t: "demo", ...demo, state: "ended", reason: "a_new_word" });
    expect(screen.getByRole("heading", { name: "For Ada has stopped." })).toBeVisible();
    expect(screen.getByRole("status")).toHaveTextContent("What you did on it is being saved.");
    state = "paused";
    more = { keeps_data: true, data };
    await later(3_000);
    expect(screen.getByRole("status")).toHaveTextContent(`Saved ${when(data.saved_at)}. Its apps and their files stay, open apps are closed.`);
    const asked = fetched.mock.calls.length;
    await later(9_000);
    expect(fetched.mock.calls.length, "then it asks no more").toBe(asked);
  });

  describe("when its Mac has to go", () => {
    const moves = () => screen.queryByRole("heading", { name: "For Ada moves to another Mac." });
    const ends = () => say({ t: "demo", ...demo, state: "ended", reason: "moving" });
    beforeEach(async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      more = { keeps_data: true, data: before };
      begins();
    });

    it.each<[string, Partial<Phone>, RegExp]>([
      ["one that is saved", { keeps_data: true }, /Its Mac gets an update, or its owner needs it\. It is saved first, then it opens again on another Mac\.$/],
      ["one that is not", { keeps_data: false }, /Then you can open it again on another Mac, and it starts fresh\.$/],
      ["one for one time", { stays: false }, /Then this phone is gone, with what you did on it\.$/],
    ])("he reads why before, and when to the second: %s", async (_, phone, words) => {
      more = phone;
      await show();
      await picture();
      await say({ t: "warning", reason: "moving", seconds: 70 });
      expect(screen.getByRole("timer")).toHaveTextContent("1:10 left.");
      expect(screen.getByRole("timer").closest("p")).toHaveTextContent(words);
      expect(screen.queryByRole("link", { name: "Buy GRID" }), "that would not help").toBeNull();
      await later(5_000);
      expect(screen.getByRole("timer")).toHaveTextContent("1:05 left.");
      await say({ t: "warning", reason: "none", seconds: 0 });
      expect(screen.queryByRole("timer"), "its owner has changed his mind").toBeNull();
    });

    it("it is saved, and opens again by itself", async () => {
      await show();
      await picture();
      state = "saving";
      await ends();
      expect(moves()).toBeVisible();
      expect(screen.getByText("Its Mac gets an update, or its owner needs it. What you did last is being saved. Then it opens again by itself, and until then it costs nothing.")).toBeVisible();
      await later(30_000);
      expect(opened(), "not before all is saved").toBe(1);
      state = "paused";
      more = { keeps_data: true, data };
      await later(3_000);
      expect(chosen(), "with what was saved last").toEqual([undefined, undefined]);
      expect(Socket.all).toHaveLength(2);
      await picture();
      expect(moves()).toBeNull();
    });

    it("it does not go on by itself without what he did last: he reads what is lost", async () => {
      await show();
      await picture();
      state = "saving";
      await ends();
      state = "paused";
      more = { keeps_data: true, data: before, trouble: "cut_off" };
      await later(3_000);
      expect(screen.getByRole("heading", { name: "The Mac under it went away." })).toBeVisible();
      expect(screen.getByRole("status")).toHaveTextContent(`It opens as it was ${when(before.saved_at)}. Anything you did after that is lost: the Mac stopped before it could save it.`);
      await later(9_000);
      expect(opened()).toBe(1);
      await press("Open it again");
      expect(opened()).toBe(2);
    });

    it("it is not taken from another window where he has opened it meanwhile", async () => {
      await show();
      await picture();
      state = "saving";
      await ends();
      state = "running";
      await later(3_000);
      expect(screen.getByRole("heading", { name: "The Mac under it went away." })).toBeVisible();
      expect(opened()).toBe(1);
    });

    it("one for one time is gone, and he can make a new one with the same app", async () => {
      stays = false;
      more = { keeps_data: false, apps: [{ id: "1", app: "Shop", build_id: "b", artifact: "a" }] };
      await show();
      await picture();
      await ends();
      expect(screen.getByText("It gets an update, or its owner needs it. This phone was made for one time and is gone. Its app is still here.")).toBeVisible();
      expect(screen.getByRole("link", { name: "Make a new phone" })).toHaveAttribute("href", `/phones/new?build=b&file=a&workspace=${WORKSPACE}`);
      expect(screen.queryByRole("button", { name: /again/ })).toBeNull();
    });
  });

  it("says when somebody else's window has taken it, and takes it back", async () => {
    state = "running";
    begins();
    await show();
    await act(async () => Socket.all[0]!.onclose!({ code: 4409 }));
    expect(screen.getByRole("heading", { name: "You have it open somewhere else." })).toBeVisible();
    await press("Go on here");
    expect(Socket.all).toHaveLength(2);
    expect(opened(), "it is the same opening").toBe(1);
  });

  it.each([
    ["paused", true, "For Ada is paused."],
    ["paused", false, "This phone was made for one time and is gone."],
    ["deleted", true, "This phone is deleted."],
  ] as const)("does not say that it is open elsewhere once it is not: %s, stays: %s", async (then, always, title) => {
    stays = always;
    state = "running";
    begins();
    await show();
    await act(async () => Socket.all[0]!.onclose!({ code: 4409 }));
    expect(screen.getByRole("heading", { name: "You have it open somewhere else." })).toBeVisible();
    state = then;
    await act(async () => void document.dispatchEvent(new Event("visibilitychange")));
    expect(await screen.findByRole("heading", { name: title })).toBeVisible();
    expect(screen.queryByRole("button", { name: "Go on here" })).toBeNull();
  });
});
