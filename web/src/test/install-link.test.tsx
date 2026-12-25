/** The page behind an install link, with a made-up service. web/tests/install has the real one. */
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { InstallLink } from "@/app/install/link";
import { previewOf } from "@/app/install/page-of-link";
import { installAppUrl } from "@/lib/hosts";
import { isIPhone, waitFor as pauseOf } from "@/lib/install/lookup";
import type { At } from "@/lib/install/words";

const REFERENCE = "r".repeat(43);
const app = {
  kind: "own",
  name: "My Demo",
  maker: "",
  size: 62_914_560,
  minimum_ios: "17.0",
  expires_at: "2026-12-26T00:07:00Z",
  usable: true,
};

let answer: () => Response | Promise<Response>;
const fetched = vi.fn((_url: string, _init: RequestInit) => Promise.resolve(answer()));
const json = (status: number, body: unknown, headers = {}) => new Response(JSON.stringify(body), { status, headers });
const refuse = (status: number, error: string, pause?: number) => () =>
  json(status, { error, message: "a sentence in English" }, pause ? { "Retry-After": String(pause) } : {});

const settle = (ms = 0) => act(() => vi.advanceTimersByTimeAsync(ms));
const open = async (hash: string, at: At = "b", appUrl = "") => {
  window.history.replaceState(null, "", `/install/${at}${hash}`);
  const shown = render(<InstallLink at={at} buildUrl="https://build.example" appUrl={appUrl} />);
  await settle();
  return shown;
};
const heading = () => screen.getByRole("heading", { level: 1 });
/** What stands there for a person: not the invisible texts that keep the place of others. */
const text = () => {
  const all = document.body.cloneNode(true) as HTMLElement;
  all.querySelectorAll("[aria-hidden]").forEach((e) => e.remove());
  return all.textContent!.replace(/\s+/g, " ");
};
const visible = (now: boolean) => {
  vi.spyOn(document, "visibilityState", "get").mockReturnValue(now ? "visible" : "hidden");
  return act(async () => void document.dispatchEvent(new Event("visibilitychange")));
};

const NOT_WHOLE =
  "This link is not whole.A part of it got lost on the way. Go back to where you found it and open it there again, or ask for it once more in another way, such as by mail.";
const OVER = "This link no longer works.It was used already, or its time is over. ";
const FROM_MY_APP = "You get a new one on the page of your app: tap “Install on this iPhone” there once more.";
const FROM_SOMEBODY = "Ask whoever sent it to you for a new one.";

beforeEach(() => {
  vi.useFakeTimers();
  vi.stubEnv("TZ", "Asia/Muscat");
  vi.spyOn(Math, "random").mockReturnValue(0);
  sessionStorage.clear();
  localStorage.clear();
  fetched.mockClear();
  answer = () => json(200, app);
  vi.stubGlobal("fetch", fetched);
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.unstubAllEnvs();
  vi.restoreAllMocks();
});

describe("a link that can be used", () => {
  it("shows the app, and only looks at the link", async () => {
    await open(`#${REFERENCE}`);
    expect(heading()).toHaveTextContent("Your app is ready for your phone");
    expect(text()).toContain("AppMy Demo");
    expect(screen.getByText("My Demo").tagName).toBe("BDI"); // a name in Hebrew does not turn what is beside it
    expect(text()).toContain("Size60.0 MB");
    expect(text()).toContain("NeedsiOS 17.0 or later");
    expect(text()).toContain("The app that installs it is not out yet. Keep this link: it is good until Saturday 26 December at 04:07. It works once, for one iPhone.");
    expect(text()).toContain("Have you not built an app? Then this link is not for you. Do not install it, whatever its name says.");
    expect(screen.queryByRole("button", { name: /open/i })).toBeNull();

    expect(fetched).toHaveBeenCalledOnce();
    const [url, init] = fetched.mock.calls[0]!;
    expect([url, init.method, init.body, init.credentials, init.referrerPolicy, init.cache]).toEqual([
      "https://build.example/v1/install-links/lookup",
      "POST",
      `{"reference":"${REFERENCE}"}`,
      "omit",
      "no-referrer",
      "no-store",
    ]);
  });

  it("stays in the address for a reload and for another browser, and is kept nowhere else", async () => {
    await open(`#${REFERENCE}`);
    expect(window.location.hash).toBe(`#${REFERENCE}`);
    expect([document.title, JSON.stringify(window.history.state)].join()).not.toContain(REFERENCE);
    expect([localStorage.length, sessionStorage.length]).toEqual([0, 0]);
  });

  it("names a maker only with a word of caution, and none if there is none", async () => {
    await open(`#${REFERENCE}`);
    expect(text()).toContain("The link is good. To look at it here does not use it up.");
    expect(text()).not.toMatch(/from “|unknown/);
    cleanup();
    answer = () => json(200, { ...app, maker: "A Big Bank" });
    await open(`#${REFERENCE}`);
    expect(text()).toContain("It says that it is from “A Big Bank”. We have not checked that.");
  });

  it("believes the server about whose app it is, and not the address", async () => {
    answer = () => json(200, { ...app, kind: "invitation" });
    await open(`#${REFERENCE}`);
    expect(heading()).toHaveTextContent("Somebody shares an app with you");
    expect(text()).toContain("Install it only if you know who sent it to you. We have checked neither who that is nor the app, whatever its name says.");
    answer = refuse(410, "link_used");
    await visible(true);
    await settle();
    expect(text()).toBe(OVER + FROM_SOMEBODY);
    cleanup(); // and after a reload, when the address is all that the page has
    render(<InstallLink at="b" buildUrl="https://build.example" appUrl="" />);
    await settle();
    expect(text()).toBe(OVER + FROM_SOMEBODY);
  });

  it("does without the two newest fields", async () => {
    const { minimum_ios: _, expires_at: __, ...old } = app;
    answer = () => json(200, old);
    await open(`#${REFERENCE}`);
    expect(text()).toContain("Needsan iPhone");
    expect(text()).toContain("Keep this link: it is good for 24 hours after it was made.");
  });

  it("asks again when somebody comes back, and says it when the link was used meanwhile", async () => {
    await open(`#${REFERENCE}`);
    await visible(false);
    await settle(3_600_000);
    expect(fetched).toHaveBeenCalledOnce();
    answer = refuse(410, "link_used");
    await visible(true);
    await settle();
    expect(text()).toBe(OVER + FROM_MY_APP);
  });

  it("does not call a link good for ever on a page that stays open", async () => {
    await open(`#${REFERENCE}`);
    answer = refuse(410, "link_expired");
    await settle(3_600_000);
    expect(fetched).toHaveBeenCalledTimes(2);
    expect(text()).toBe(OVER + FROM_MY_APP);
  });

  it("says where the app is, once there is a place", async () => {
    await open(`#${REFERENCE}`, "b", "https://store.example/app");
    expect(screen.getByRole("link", { name: "Get the app" })).toHaveAttribute("href", "https://store.example/app");
    expect(text()).toContain("Then go back to where you found this link and tap it once more: it is good until Saturday 26 December at 04:07.");
    expect(text()).not.toContain("not out yet");
  });
});

describe("copy the link", () => {
  const press = () => act(async () => void fireEvent.click(screen.getByRole("button", { name: "Copy the link" })));
  // jsdom has none.
  const clipboard = (writeText?: (s: string) => Promise<void>) =>
    Object.defineProperty(navigator, "clipboard", { configurable: true, value: writeText && { writeText } });
  afterEach(() => void Reflect.deleteProperty(navigator, "clipboard"));

  it("copies all of it, without what a messenger has put into the address", async () => {
    const write = vi.fn(async (_: string) => {});
    clipboard(write);
    await open(`?from=chat#${REFERENCE}`);
    await press();
    expect(write).toHaveBeenCalledExactlyOnceWith(`${window.location.origin}/install/b#${REFERENCE}`);
    expect(screen.getByText("The link is copied.")).toHaveRole("status");
    expect(screen.queryByRole("textbox")).toBeNull();
  });

  it.each([
    ["refuses", () => clipboard(() => Promise.reject(new DOMException("no", "NotAllowedError")))],
    ["knows no clipboard", () => clipboard()],
  ])("gives it by hand when the browser %s", async (_, browser) => {
    browser();
    await open(`#${REFERENCE}`);
    await press();
    const field = screen.getByRole<HTMLInputElement>("textbox", { name: "The link" });
    expect(field).toHaveValue(`${window.location.origin}/install/b#${REFERENCE}`);
    expect(field).toHaveFocus();
    expect(field.selectionEnd! - field.selectionStart!).toBe(field.value.length);
  });
});

describe("a link that is over", () => {
  it.each<[number, string, At, string]>([
    [404, "link_unknown", "b", NOT_WHOLE],
    [404, "link_unknown", "i", NOT_WHOLE],
    [410, "link_used", "b", OVER + FROM_MY_APP],
    [410, "link_used", "i", OVER + FROM_SOMEBODY],
    [410, "link_expired", "b", OVER + FROM_MY_APP],
    [410, "link_expired", "i", OVER + FROM_SOMEBODY],
    [410, "link_replaced", "b", `There is a newer version.This link belongs to an older one. ${FROM_MY_APP}`],
    [410, "link_replaced", "i", `There is a newer version.This link belongs to an older one. ${FROM_SOMEBODY}`],
    [410, "link_withdrawn", "b", "This link no longer works.It was taken back."],
  ])("%d %s at /install/%s", async (status, word, at, words) => {
    answer = refuse(status, word);
    const { unmount } = await open(`#${REFERENCE}`, at);
    expect(text()).toBe(words);
    expect(heading()).toHaveFocus();
    // It is of no use any more. So it goes out of the address, and a reload still knows why.
    expect(window.location.href).toBe(`${window.location.origin}/install/${at}`);
    expect(JSON.stringify(window.history.state)).not.toContain(REFERENCE);
    await settle(600_000);
    expect(fetched).toHaveBeenCalledOnce();

    unmount();
    render(<InstallLink at={at} buildUrl="https://build.example" appUrl="" />);
    await settle();
    expect(text()).toBe(words);
    expect(fetched).toHaveBeenCalledOnce();
  });

  it.each([".", ")", "%E2%80%9D", "%20", "&from=chat", "?a=b", "/", "="])("does not mind what a messenger has put behind it: %j", async (behind) => {
    const write = vi.fn(() => Promise.resolve());
    vi.stubGlobal("navigator", { userAgent: "iPhone", clipboard: { writeText: write } });
    await open(`#${REFERENCE}${behind}`);
    expect(text()).toContain("AppMy Demo");
    expect(fetched.mock.calls[0]![1].body).toBe(`{"reference":"${REFERENCE}"}`);
    await act(async () => void fireEvent.click(screen.getByRole("button", { name: "Copy the link" })));
    expect(write).toHaveBeenCalledExactlyOnceWith(`${window.location.origin}/install/b#${REFERENCE}`);
  });

  it.each(["", "#", "#short", `#${REFERENCE}x`, `#${REFERENCE.slice(1)}`, `#${REFERENCE.slice(1)}=`, `#.${REFERENCE}`])(
    "asks nobody about an address without a whole reference: %j",
    async (hash) => {
      await open(hash);
      expect(text()).toBe(NOT_WHOLE);
      expect(window.location.hash).toBe("");
      expect(fetched).not.toHaveBeenCalled();
    },
  );

  it("does not show a word that somebody else has put into the history", async () => {
    window.history.replaceState({ iogridLinkIsOver: "constructor" }, "", "/install/b");
    render(<InstallLink at="b" buildUrl="https://build.example" appUrl="" />);
    await settle();
    expect(text()).toBe(NOT_WHOLE);
  });

  it("takes an answer without a use for one that is over", async () => {
    answer = () => json(200, { ...app, usable: false });
    await open(`#${REFERENCE}`);
    expect(text()).toBe(OVER + FROM_MY_APP);
  });

  it("looks at another link that is opened in the same tab", async () => {
    answer = refuse(410, "link_used");
    await open(`#${REFERENCE}`);
    answer = () => json(200, { ...app, name: "Another App" });
    const other = "o".repeat(43);
    window.history.replaceState(null, "", `/install/b#${other}`);
    act(() => void window.dispatchEvent(new HashChangeEvent("hashchange")));
    await settle();
    expect(text()).toContain("AppAnother App");
    expect(fetched.mock.calls[1]![1].body).toBe(`{"reference":"${other}"}`);
  });
});

describe("two links in one tab", () => {
  it("does not take the late answer for the first one as one for the second", async () => {
    let late = (_: Response) => {};
    answer = () => new Promise((r) => (late = r));
    await open(`#${REFERENCE}`);
    answer = () => json(200, { ...app, name: "Another App" });
    const other = "o".repeat(43);
    window.history.replaceState(null, "", `/install/b#${other}`);
    act(() => void window.dispatchEvent(new HashChangeEvent("hashchange")));
    await settle();
    late(refuse(410, "link_used")());
    await settle();
    expect(text()).toContain("AppAnother App");
    expect(window.location.hash).toBe(`#${other}`);
  });
});

describe("without an answer", () => {
  const BUSY = "We cannot look at your link at the moment. This page tries again by itself.";

  it("is whole before it, and has the room for what comes", () => {
    const html = document.createElement("div");
    html.innerHTML = renderToStaticMarkup(<InstallLink at="i" buildUrl="https://build.example" appUrl="" />);
    const said = html.textContent!;
    expect(html.querySelector("h1")).toHaveTextContent("Somebody shares an app with you");
    expect(said).toContain("This link brings an app of somebody else to your phone.");
    const visible = html.cloneNode(true) as HTMLElement;
    visible.querySelectorAll("[aria-hidden]").forEach((e) => e.remove());
    expect(visible.textContent, "nobody knows yet for which phone").not.toMatch(/iPhone|Android/);
    expect(said).toContain("Keep this link: it is good for 24 hours after it was made.");
    expect(html.querySelector("noscript")).toHaveTextContent("Without JavaScript this page cannot show the app, get it or copy the link.");
    expect([...html.querySelectorAll("dt")].map((d) => d.textContent)).toEqual(["App", "Size", "Needs"]);
    expect(html.querySelectorAll("dd > [aria-hidden]")).toHaveLength(3);
  });

  it.each([
    [503, "busy", 5],
    [503, "trust_unknown", 7],
    [429, "too_many_requests", 61],
  ])("waits as long as the server wants: %d %s", async (status, word, pause) => {
    answer = refuse(status, word, pause);
    await open(`#${REFERENCE}`);
    expect(text()).toContain(BUSY);
    expect(window.location.hash).toBe(`#${REFERENCE}`);
    // Neither the time nor a person who comes back makes it earlier.
    await settle(pause * 1000 - 1);
    await visible(true);
    expect(fetched).toHaveBeenCalledOnce();
    answer = () => json(200, app);
    await settle(1);
    expect(fetched).toHaveBeenCalledTimes(2);
    expect(text()).toContain("AppMy Demo");
  });

  it.each([
    ["a late body", refuse(408, "late_body")],
    ["a fault of ours", refuse(500, "internal_error")],
    ["the 404 of the entry, which is not our word", () => new Response("404 page not found\n", { status: 404 })],
    ["the 503 of the entry", () => new Response("no available server\n", { status: 503 })],
    ["an answer that is none", () => json(200, { hello: "you" })],
  ])("goes on asking after %s, more and more slowly", async (_, no) => {
    answer = no;
    await open(`#${REFERENCE}`);
    expect(text()).toContain(BUSY);
    for (const [i, seconds] of [5, 10, 20, 40, 60, 60].entries()) {
      await settle(seconds * 1000 - 1);
      expect(fetched).toHaveBeenCalledTimes(i + 1);
      await settle(1);
      expect(fetched).toHaveBeenCalledTimes(i + 2);
    }
  });

  it("goes on at once when the connection is there again", async () => {
    answer = () => Promise.reject(new TypeError("no network"));
    await open(`#${REFERENCE}`);
    expect(text()).toContain("We do not reach our service. Look at your connection: this page tries again by itself.");
    answer = () => json(200, app);
    act(() => void window.dispatchEvent(new Event("online")));
    await settle();
    expect(text()).toContain("AppMy Demo");
    await settle(600_000);
    expect(fetched).toHaveBeenCalledTimes(2);
  });

  it("says that it takes long, and asks nobody twice at a time", async () => {
    let done = (_: Response) => {};
    answer = () => new Promise((r) => (done = r));
    await open(`#${REFERENCE}`);
    expect(text()).toContain("One moment …");
    await settle(5000);
    expect(text()).toContain("This takes longer than usual.");
    await visible(true);
    expect(fetched).toHaveBeenCalledOnce();
    done(json(200, app));
    await settle();
    expect(text()).toContain("AppMy Demo");
  });

  it("does not ask while nobody looks", async () => {
    answer = refuse(503, "busy", 5);
    await open(`#${REFERENCE}`);
    await visible(false);
    await settle(3_600_000);
    expect(fetched).toHaveBeenCalledOnce();
    await visible(true);
    await settle();
    expect(fetched).toHaveBeenCalledTimes(2);
  });

  it("comes back a little later than all the others", () => {
    vi.mocked(Math.random).mockReturnValue(1);
    expect([pauseOf(0), pauseOf(0, 60)]).toEqual([6250, 75_000]);
  });
});

describe("on another device", () => {
  const device = (userAgent: string, maxTouchPoints: number, width: number, height: number) =>
    isIPhone({ userAgent, maxTouchPoints } as Navigator, { width, height } as Screen);

  it("knows an iPhone, also one whose Safari says that it is a Mac", () => {
    const mac = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Safari/605.1.15";
    expect(device("Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15", 5, 375, 667)).toBe(true);
    expect(device(mac, 5, 375, 667)).toBe(true);
    expect(device(mac, 5, 667, 375)).toBe(true);
    expect(device(mac, 5, 820, 1180)).toBe(false); // an iPad
    expect(device(mac, 0, 1440, 900)).toBe(false);
    expect(device("Mozilla/5.0 (Linux; Android 15; Pixel 9) AppleWebKit/537.36", 5, 412, 915)).toBe(false);
  });

  it("says so, and draws the link for the camera of the iPhone", async () => {
    await open(`#${REFERENCE}`); // jsdom is no iPhone
    expect(text()).toContain("This is not an iPhone. Open this link on your iPhone: copy it here, and send it there.");
    expect(text()).not.toContain("paste the link there");
    expect(text()).toContain("Or copy the link, and send it to your phone.");
    expect(text()).not.toContain("so that you find it again");
    const code = screen.getByRole("img", { name: "QR code of this link", hidden: true });
    expect(code.querySelectorAll("path")).toHaveLength(2);
  });
});

describe("the preview in a messenger", () => {
  it.each<[At, string]>([
    ["b", "Your app is ready for your phone"],
    ["i", "Somebody shares an app with you"],
  ])("is the same for everybody at /install/%s, and names no address", (at, title) => {
    const m = previewOf(at);
    expect([m.title, m.openGraph?.title, m.twitter?.title]).toEqual([{ absolute: title }, title, title]);
    expect(m.referrer).toBe("no-referrer");
    expect(JSON.stringify(m)).not.toMatch(/canonical|"url"|http/);
  });
});

describe("the place of the app that installs", () => {
  it.each([
    ["", ""],
    ["https://store.example/app?id=1", "https://store.example/app?id=1"],
    ["http://store.example/app", ""],
    ["javascript:alert(1)", ""],
    ["data:text/html,x", ""],
    ["word://install", ""],
    ["https://user:secret@store.example/", ""],
    ["store.example", ""],
  ])("%j is %j", (value, url) => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    vi.stubEnv("IOGRID_INSTALL_APP_URL", value);
    expect(installAppUrl()).toBe(url);
  });
});
