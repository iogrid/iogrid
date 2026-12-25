/** The page behind an install link for Android, and the contract (docs/contracts/builds-v1), with a made-up service. */
import { readFileSync } from "node:fs";
import path from "node:path";
import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { InstallLink } from "@/app/install/link";
import { FILE_NEWS, REFUSALS, STEPS, WARNINGS, asksFor, registration } from "@/lib/install/android-words";
import { askForFile, isApple, isInsideApp, lookUp, type Found } from "@/lib/install/lookup";
import { platformOf } from "@/lib/platform";
import { ENDS, type At } from "@/lib/install/words";

const contract = JSON.parse(readFileSync(path.resolve(__dirname, "../../../docs/contracts/builds-v1/vectors.json"), "utf8"));
/** A section that is gone or empty must not make a test green. */
function section<T>(name: string, list: "cases" | "words"): T[] {
  const all = contract[name]?.[list] as T[] | undefined;
  if (!all?.length) throw new Error(`the contract has no ${name}.${list}`);
  return all;
}
const lookups = section<{ name: string; platform: string | null; answer: Found }>("lookups", "cases");
const downloads = section<{ name: string; status: number; answer: { url: string } }>("downloads", "cases");
const app = lookups.find((l) => l.name === "android")!.answer;

const REFERENCE = "r".repeat(43);
const BUILD = new URL(downloads[0]!.answer.url).origin;
const PIXEL = "Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Mobile Safari/537.36";
const MESSENGER = "Mozilla/5.0 (Linux; Android 15; Pixel 9 Build/AP4A; wv) AppleWebKit/537.36 (KHTML, like Gecko) Version/4.0 Chrome/143.0.0.0 Mobile Safari/537.36";
const IPHONE = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15";

let found: () => Response | Promise<Response>;
let file: () => Response | Promise<Response>;
const fetched = vi.fn((url: string, _init: RequestInit) => Promise.resolve(url.endsWith("/download") ? file() : found()));
const json = (status: number, body: unknown, headers = {}) => new Response(JSON.stringify(body), { status, headers });
const refuse = (status: number, error: string) => () => json(status, { error, message: "a sentence" });
const asked = (what: string) => fetched.mock.calls.filter(([url]) => url === `${BUILD}/v1/install-links/${what}`);

const went = vi.fn((_: string) => {});
const settle = (ms = 0) => act(() => vi.advanceTimersByTimeAsync(ms));
const open = async (at: At = "b", userAgent = PIXEL) => {
  vi.stubGlobal("navigator", { userAgent, maxTouchPoints: 5 });
  window.history.replaceState(null, "", `/install/${at}#${REFERENCE}`);
  const shown = render(<InstallLink at={at} buildUrl={BUILD} appUrl="" />);
  await settle();
  return shown;
};
const text = () => {
  const all = document.body.cloneNode(true) as HTMLElement;
  all.querySelectorAll("[aria-hidden=true]").forEach((e) => e.remove());
  return all.textContent!.replace(/\s+/g, " ");
};
const button = () => screen.queryByRole("button", { name: "Get the app" });
const press = async () => {
  fireEvent.click(button()!);
  await settle();
};
const comeBack = async () => {
  act(() => void document.dispatchEvent(new Event("visibilitychange")));
  await settle();
};

beforeEach(() => {
  vi.useFakeTimers();
  vi.stubEnv("TZ", "Asia/Muscat");
  fetched.mockClear();
  went.mockClear();
  found = () => json(200, app);
  file = () => json(201, downloads[0]!.answer);
  vi.stubGlobal("fetch", fetched);
  // jsdom goes nowhere, and lets nobody watch `assign`.
  const { location } = window;
  vi.stubGlobal("location", new Proxy({} as Location, {
    get: (_, name) => (name === "assign" ? went : Reflect.get(location, name)),
  }));
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.unstubAllEnvs();
});

describe("the contract", () => {
  it.each(lookups)("reads a lookup: $name", async ({ platform, answer }) => {
    found = () => json(200, answer);
    const a = await lookUp(BUILD, REFERENCE);
    expect(a).toEqual({ ok: true, value: answer });
    expect(platformOf(answer) ?? null).toBe(platform);
  });
  it.each(downloads)("reads a download: $name", async ({ status, answer }) => {
    file = () => json(status, answer);
    expect(await askForFile(BUILD, REFERENCE)).toEqual({ ok: true, value: answer });
  });
  it("has a sentence for each refusal and each warning, and no other", () => {
    expect([...REFUSALS.keys()].sort()).toEqual(section<{ word: string }>("refusals", "words").map((r) => r.word).sort());
    expect([...WARNINGS.keys()].sort()).toEqual(section<string>("warnings", "words").sort());
  });
});

describe("on the Android phone", () => {
  it("says what the app is, how long the link is good, and each thing to tap", async () => {
    await open();
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Your app is ready for your phone");
    const said = text();
    for (const part of [
      "AppShop",
      "NeedsAndroid 8.0 or later",
      "Keep this link until you have the app: it is good until Saturday 2 January at 07:04. It gives the app five times.",
      "The app can ask you for: your camera. You say yes or no when it does.",
      "On some phones the words are a little different.",
      "Does your browser not get the app? Copy the link, and open it in another browser, such as Chrome.",
    ]) expect(said).toContain(part);
    expect(said).not.toMatch(/iPhone|iOS|not out yet/);
    const steps = within(screen.getAllByRole("list").find((l) => l.tagName === "OL")!).getAllByRole("listitem");
    expect(steps.map((s) => s.textContent)).toEqual(STEPS.map((s) => `${s.title} ${s.text}`));
  });

  it("warns before the button, only of what holds for this app", async () => {
    await open();
    const first = screen.getByRole("heading", { name: "Read this first" });
    expect(within(first.parentElement!).getAllByRole("listitem").map((l) => l.textContent)).toEqual([WARNINGS.get("debug_key"), WARNINGS.get("debuggable")]);
    expect(first.compareDocumentPosition(button()!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    cleanup();
    found = () => json(200, { ...app, warnings: ["a_word_of_later"], permissions: ["android.permission.INTERNET"] });
    await open();
    expect(screen.queryByRole("heading", { name: "Read this first" })).toBeNull();
    expect(text()).not.toMatch(/a_word_of_later|can ask you for/);
    expect(text()).toContain("All that it may ask for or doandroid.permission.INTERNET");
  });

  it("asks for the file in a body, and gives the browser its address", async () => {
    await open();
    expect(asked("download")).toHaveLength(0); // to look at the page takes none of the five
    await press();
    const [[url, init]] = asked("download") as [[string, RequestInit]];
    expect(url).not.toContain(REFERENCE);
    expect([init.method, init.body, init.credentials, init.referrerPolicy]).toEqual(["POST", `{"reference":"${REFERENCE}"}`, "omit", "no-referrer"]);
    expect(went).toHaveBeenCalledExactlyOnceWith(downloads[0]!.answer.url);
    expect(screen.getByText(FILE_NEWS.given)).toHaveRole("status");
  });

  it("does not ask twice for one file, and keeps the focus where it is", async () => {
    let done = (_: Response) => {};
    file = () => new Promise((r) => (done = r));
    await open();
    button()!.focus();
    await press();
    await press();
    expect(asked("download")).toHaveLength(1);
    expect(screen.getByText(FILE_NEWS.asking)).toHaveRole("status");
    expect(button()).toHaveFocus();
    done(json(201, downloads[0]!.answer));
    await settle();
    expect(went).toHaveBeenCalledOnce();
  });

  it("keeps the steps for whoever has the file, although the link gives no more", async () => {
    await open();
    await press();
    found = refuse(410, "link_used");
    await comeBack();
    expect(text()).toContain(STEPS[3]!.title);
    file = refuse(410, "link_used");
    await press(); // now he wants another one
    expect(text()).toBe(
      "This link no longer works.It was used already, or its time is over. Make a new one in the same way as this one." +
        " Do you have the file of the app already? Then you need no link any more: open it, it is in your downloads.",
    );
    expect(window.location.hash).toBe("");
  });

  it.each([
    ["offline", () => Promise.reject(new TypeError("no network")), FILE_NEWS.offline],
    ["busy", refuse(503, "busy"), FILE_NEWS.failed],
    ["a word that it does not know", refuse(422, "a_word_of_later"), FILE_NEWS.failed],
    ["other_platform", refuse(409, "other_platform"), REFUSALS.get("other_platform")!],
  ])("stays and says what to do: %s", async (_, no, said) => {
    file = no;
    await open();
    await press();
    expect(screen.getByText(said)).toHaveRole("status");
    expect(went).not.toHaveBeenCalled();
    expect(window.location.hash).toBe(`#${REFERENCE}`);
  });

  it.each([
    "https://elsewhere.example/v1/install-files/x/Shop.apk",
    `${BUILD}/v1/builds/x`,
    "javascript:alert(1)//v1/install-files/",
    "/v1/install-files/x/Shop.apk",
  ])("goes to no other address: %s", async (url) => {
    file = () => json(201, { url });
    await open();
    await press();
    expect(went).not.toHaveBeenCalled();
    expect(screen.getByText(FILE_NEWS.failed)).toBeInTheDocument();
  });

  it("knows the browser of a messenger", async () => {
    await open("b", MESSENGER);
    expect(text()).toContain("You see this page inside another app, which may not get the file.");
    expect(button()).toBeInTheDocument();
    cleanup();
    await open();
    expect(text()).not.toContain("inside another app");
  });

  it("has the rest under two titles that one opens", async () => {
    await open();
    const titles = [...document.querySelectorAll("details")].map((d) => [d.open, d.querySelector("summary")!.textContent]);
    expect(titles).toEqual([[false, "It does not work"], [false, "More about this app"]]);
    expect(text()).toContain("the app needs Android 8.0 or later. In the settings");
    expect(text()).toContain("com.example.shop");
    expect(text()).toContain("0f 4b 1f 0d");
    expect(text()).toContain(registration("unknown"));
  });

  it.each([
    ["no", "Google does not know who signed this app."],
    ["other_key", "Google knows an app of this name with another signature."],
  ])("warns when Google says %s about the maker", async (registered, said) => {
    found = () => json(200, { ...app, warnings: [], registered });
    await open("i");
    expect(within(screen.getByRole("heading", { name: "Read this first" }).parentElement!).getByRole("listitem")).toHaveTextContent(said);
  });
});

describe("elsewhere", () => {
  it.each([
    ["an iPhone", IPHONE],
    ["an iPad that says it is a Mac", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Safari/605.1.15"],
  ])("gives no file to %s, which could do nothing with it", async (_, userAgent) => {
    await open("b", userAgent);
    expect(button()).toBeNull();
    expect(screen.queryByText("Step by step")).toBeNull();
    expect(text()).toContain("This is not an Android phone. Open this link on your Android phone: copy it here, and send it there.");
  });

  it("does not take a kind of phone that it does not know for one that it knows", async () => {
    found = () => json(200, lookups.find((l) => l.platform === null)!.answer);
    await open();
    expect(text()).toBe("This page does not know this kind of app yet.Load it again later. Nothing has happened to your link.");
    expect(window.location.hash).toBe(`#${REFERENCE}`);
  });

  it("tells whoever opens a dead link on an Android phone nothing about an iPhone", async () => {
    found = refuse(410, "link_used");
    for (const at of ["b", "i"] as const) {
      await open(at);
      expect(text()).not.toMatch(/iPhone/);
      cleanup();
    }
    for (const [word, words] of ENDS) expect(words("b", "android").text, word).not.toMatch(/iPhone/);
  });

  it("remembers for which phone a link was that is over", async () => {
    await open();
    found = refuse(410, "link_replaced");
    await comeBack();
    const over = "There is a newer version.This link belongs to an older one. Make a new one in the same way as this one.";
    expect(text()).toBe(over);
    cleanup();
    vi.stubGlobal("navigator", { userAgent: IPHONE });
    render(<InstallLink at="b" buildUrl={BUILD} appUrl="" />);
    await settle();
    expect(text()).toBe(over);
  });
});

describe("the words", () => {
  it("names what an app asks for once, and leaves out what Android gives without a question", () => {
    const names = (...n: string[]) => n.map((x) => `android.permission.${x}`);
    expect(asksFor(names("ACCESS_FINE_LOCATION", "ACCESS_COARSE_LOCATION", "INTERNET", "health.READ_STEPS", "READ_SMS"))).toEqual(["your location", "your text messages", "your health data"]);
    expect(asksFor(["com.example.permission.CAMERA", ...names("CAMERA_OPEN_CLOSE_LISTENER")])).toEqual([]);
  });

  it("tells the devices apart", () => {
    const n = (userAgent: string, maxTouchPoints = 5) => ({ userAgent, maxTouchPoints }) as Navigator;
    expect([n(IPHONE), n(PIXEL), n(MESSENGER)].map(isApple)).toEqual([true, false, false]);
    expect([n(IPHONE), n(PIXEL), n(MESSENGER)].map(isInsideApp)).toEqual([false, false, true]);
    expect(isApple(n("Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)", 0))).toBe(false);
  });
});
