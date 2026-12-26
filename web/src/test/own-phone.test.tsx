/** The page of one phone for its owner, with a made-up service. From the start on it is the page of a demo (demo-page.test.tsx). */
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { OwnPhone } from "@/app/phone/[id]/own-phone";
import type { ToServer } from "@/lib/demo/protocol";
import { clock, OWNER, pausesHere, when, type Phone, type PhoneCredit } from "@/lib/phones";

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
const fetched = vi.fn(async (url: string, init: RequestInit = {}) => {
  const { pathname, searchParams } = new URL(url, "http://localhost");
  expect(searchParams.get("workspace_id")).toBe(WORKSPACE);
  const call = `${init.method ?? "GET"} ${pathname.replace(PLACE, "") || "/"}`;
  const no = refused[call];
  if (no) return Response.json({ error: no[1] }, { status: no[0] });
  if (call === "POST /open") return Response.json({ id: "d1", viewer_key: "k".repeat(43), ...demo }, { status: state === "running" ? 200 : 201 });
  const last = state === "paused" ? { last: { at: "2026-12-26T00:00:00Z", reason: "paused" } } : {};
  const phone = { id: ID, name: "For Ada", app: "Shop", platform: "android", stays, state, ...last, ...more };
  if (call === "GET /api/v1/customer/phones") return Response.json({ phones: [{ ...phone, opening: { number: 1, ...demo, picture_at } }], credit });
  return Response.json(phone);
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
const picture = async (hello: object = {}) => {
  await say({ t: "demo", ...demo, state: "running" });
  await say({ t: "hello", width: 200, height: 400, codec: "jpeg", device: "Android phone", platform: "android", ...hello });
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
    expect(screen.getByText("It uses tokens by the minute, from the moment your phone is there until you pause it.")).toBeVisible();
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

  it("shows in its menu what it has used and what is left", async () => {
    picture_at = new Date(Date.now() - 11.5 * 60_000).toISOString();
    begins();
    await show();
    await picture();
    await press("Menu");
    const menu = within(screen.getByRole("dialog", { name: "For Ada" }));
    expect(menu.getByTestId("used")).toHaveTextContent("12 minutes so far: 6 GRID. You have 23 GRID for phones, enough for 46 minutes.");
    const buy = menu.getByRole("link", { name: "Buy tokens" });
    expect(buy).toHaveAttribute("href", `/customer/billing?workspace=${WORKSPACE}`);
    expect(buy, "the phone stays").toHaveAttribute("target", "_blank");
    // He has bought some in the other tab.
    credit.balance = String(33 * GRID);
    await act(async () => void window.dispatchEvent(new Event("focus")));
    expect(menu.getByTestId("used")).toHaveTextContent("You have 33 GRID for phones, enough for 66 minutes.");
    // The menu opens again: a second look, but not when the focus only goes from one entry to the next.
    credit.balance = String(13 * GRID);
    await act(async () => void buy.dispatchEvent(new FocusEvent("focusin", { bubbles: true, relatedTarget: buy.parentElement })));
    expect(menu.getByTestId("used")).toHaveTextContent("You have 33 GRID");
    await act(async () => void buy.dispatchEvent(new FocusEvent("focusin", { bubbles: true, relatedTarget: document.body })));
    expect(menu.getByTestId("used")).toHaveTextContent("You have 13 GRID for phones, enough for 26 minutes.");
    // No answer: the last numbers stay.
    refused["GET /api/v1/customer/phones"] = [503, "busy"];
    await act(async () => void window.dispatchEvent(new Event("focus")));
    expect(menu.getByTestId("used")).toHaveTextContent("You have 13 GRID");
  });

  it("leads to buying when the tokens run out, beside the phone", async () => {
    begins();
    await show();
    await picture();
    expect(document.body).not.toHaveTextContent("Buying keeps this phone open.");
    await say({ t: "warning", reason: "no_credit", seconds: 300 });
    const warning = screen.getByText(/your tokens are nearly used up/).closest("[role=status]")!;
    expect(warning).toHaveTextContent("Buying keeps this phone open.");
    const buy = within(warning.parentElement!).getByRole("link", { name: "Buy tokens" });
    expect(buy).toHaveAttribute("href", `/customer/billing?workspace=${WORKSPACE}`);
    expect(buy).toHaveAttribute("target", "_blank");
  });

  describe("that is a whole one", () => {
    const HERS = { buttons: ["back", "home"] };
    const pressed = () => Socket.all.at(-1)!.sent.filter((m) => m.t === "button");
    const entries = () => [...screen.getByRole("dialog", { name: "For Ada" }).querySelectorAll("button")].map((b) => b.textContent);

    it("has its name over it, not that of one of its apps", async () => {
      more = { apps: [{ id: "1", app: "Shop", build_id: "b", artifact: "a" }, { id: "2", app: "Notes", build_id: "c", artifact: "a" }] };
      begins();
      await show();
      expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("For Ada is starting");
      await say({ t: "demo", ...demo });
      await say({ t: "state", state: "installing" });
      expect(screen.getAllByText("Your apps are being installed.")[0]).toBeInTheDocument();
      await say({ t: "state", state: "launching" });
      expect(screen.getAllByText("Your phone is opening.")[0], "no app opens by itself").toBeInTheDocument();
      expect(screen.getAllByRole("listitem").map((li) => li.textContent)).toEqual(["In line: done", "Fresh machine: done", "Phone starts: done", "Apps install: done", "Phone opens"]);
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
      expect(screen.queryByRole("button", { name: "Start the app again" })).toBeNull();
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
      expect(screen.getByText(/^Have you set a screen lock and forgotten how to open it\? .* Only one thing helps: delete it on the page with all your phones, and make a new one\.$/)).toBeVisible();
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
      await press("Open a link");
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
        expect(screen.getByRole("button", { name: "Open a link" })).toHaveAccessibleDescription("A web page, or a link of one of your apps.");
        await press("Open a link");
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
      await press("Open a link");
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
      expect(entries().slice(0, 6)).toEqual(["", "Back", "Turn", "Paste text", "Start the app again", "Open a link in the app"]);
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
      await press("Menu");
      await press("Pause the phone");
      expect(screen.getByText("It uses no tokens then. It is temporary, so it goes for good. Its app is still here.")).toBeInTheDocument();
      await press("Pause it");
      await say({ t: "demo", ...demo, state: "ended", reason: "ended_by_visitor" });
      expect(screen.getByRole("heading", { name: "This phone was temporary and is gone." })).toHaveFocus();
      expect(screen.getByText("Its app is still here.")).toBeVisible();
      expect(screen.queryByRole("button", { name: "Open again" })).toBeNull();
      expect(closed, "he has to read it").not.toHaveBeenCalled();
    });

    it("does not offer to open it again when the tokens are used up", async () => {
      await show();
      await say({ t: "demo", ...demo, state: "ended", reason: "no_credit" });
      expect(screen.getByRole("heading", { name: "Your tokens are used up." })).toHaveFocus();
      expect(screen.getByText("This phone was temporary and is gone. Its app is still here.")).toBeVisible();
      expect(screen.getByRole("link", { name: "Buy tokens" })).toBeVisible();
      expect(screen.queryByRole("button", { name: "Open again" })).toBeNull();
    });

    it("does not say that its app is still here when the file of that is gone", async () => {
      await show();
      await say({ t: "demo", ...demo, state: "ended", reason: "app_gone" });
      expect(screen.getByRole("heading", { name: "Its app is missing." })).toHaveFocus();
      expect(screen.getByText("We do not have its file any more, so your phone did not start. It cost you nothing. It was temporary and is gone: make a new phone with your app.")).toBeVisible();
      expect(document.body).not.toHaveTextContent("still here");
      expect(screen.queryByRole("button", { name: "Open again" })).toBeNull();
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
    expect(screen.getByText("You can bring it back for 7 days, on the page with all your phones.")).toBeVisible();
    expect(screen.queryByRole("button", { name: "Open again" })).toBeNull();
    expect(closed, "he has to read it").not.toHaveBeenCalled();
  });

  it("speaks to its owner also while the phone cannot be reached, and until his pause is heard", async () => {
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
    [{ keeps_data: true }, "You can wait, or pause it and open it on another machine, as it was saved last."],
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

  describe("without a network", () => {
    const CUT = "No connection. Your phone goes on and uses tokens.";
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
      begins();
      await show();
      await act(async () => Socket.all[0]!.onopen!());
      await picture();
      expect(document.title).toMatch(/is ready/);
    });

    it("says that the phone goes on and costs, takes nothing, and is back by itself", async () => {
      await press("Menu");
      fireEvent.click(screen.getByText("Use a text field"));
      await network("offline");
      tap();
      expect(touches(), "it would arrive much later").toBe(0);
      await cut();
      expect(document.title).toMatch(/^No connection/);
      expect(screen.getAllByRole("status")[0]).toHaveTextContent(CUT);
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
      const question = screen.getByRole("dialog", { name: "Pause the phone?" });
      await act(async () => void fireEvent.click(within(question).getByRole("button", { name: "Pause it" })));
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
    expect(screen.getByRole("heading", { name: "Your phone is paused." })).toHaveFocus();
    expect(closed).not.toHaveBeenCalled();
  });

  it("has the name that its owner gave it, not the one of its app", async () => {
    begins();
    await show();
    await say({ t: "demo", ...demo, state: "waiting", place: 1 });
    expect(screen.getByRole("heading", { name: /^Waiting to start For Ada/ })).toBeVisible();
    await picture();
    expect(document.title).toMatch(/^For Ada is ready/);
  });

  it.each([
    ["no_credit", "Your tokens are used up.", true],
    ["device_lost", "The machine stopped responding.", false],
    ["start_failed", "The app did not start.", false],
    ["no_room", "There is no room to open it.", false],
    ["app_gone", "One of its apps is missing.", false],
    ["no_machine", "No machine was free.", false],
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
    // With a missing app it would end the same way again: first he has to do something on its card.
    if (reason === "app_gone") expect(screen.queryByRole("button", { name: "Open again" })).toBeNull();
    else expect(screen.getByRole("button", { name: "Open again" })).toBeEnabled();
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
    await later(40_000);
    expect(opened(), "it only looks").toBe(1);
    expect(screen.queryByRole("button", { name: /Open|Start/ }), "a usual save takes that long").toBeNull();
    refused = {};
    state = "paused";
    await later(3_000);
    expect(chosen()).toEqual([undefined, undefined]);
    expect(Socket.all).toHaveLength(1);
  });

  it.each([
    ["the save takes long", { data }, 45_000, `Open as it was ${when(data.saved_at)}`],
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
      `We wait for the machine at the longest until ${clock(until)}. If you open the phone now, everything that the machine has not saved yet is lost.`,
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
    expect(screen.getByRole("heading", { name: "The machine of your phone gets an update." })).toBeVisible();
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
    [{ stays: false }, "It uses no tokens then. It is temporary, so it goes for good. Its app is still here."],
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
    state = "running";
    begins();
    await show();
    await act(async () => Socket.all[0]!.onclose!({ code: 4409 }));
    expect(screen.getByRole("heading", { name: "This phone is open in another tab or window." })).toBeVisible();
    await press("Use it here");
    expect(Socket.all).toHaveLength(2);
    expect(opened(), "it is the same opening").toBe(1);
  });

  it.each([
    ["paused", true, "Your phone is paused."],
    ["paused", false, "This phone was temporary and is gone."],
    ["deleted", true, "This phone is deleted."],
  ] as const)("does not say that it is open elsewhere once it is not: %s, stays: %s", async (then, always, title) => {
    stays = always;
    state = "running";
    begins();
    await show();
    await act(async () => Socket.all[0]!.onclose!({ code: 4409 }));
    expect(screen.getByRole("heading", { name: "This phone is open in another tab or window." })).toBeVisible();
    state = then;
    await act(async () => void document.dispatchEvent(new Event("visibilitychange")));
    expect(await screen.findByRole("heading", { name: title })).toBeVisible();
    expect(screen.queryByRole("button", { name: "Use it here" })).toBeNull();
  });
});
