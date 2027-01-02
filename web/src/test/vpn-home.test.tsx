/** /use/vpn: the internet through one's own computer. With a made-up service. */
import { act, cleanup, fireEvent, render as draw, screen, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { NextRequest } from "next/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { DELETE } from "@/app/api/v1/vpn/home/devices/[id]/route";
import { POST } from "@/app/api/v1/vpn/home/devices/route";
import { GET } from "@/app/api/v1/vpn/home/route";
import { DELETE as endShare } from "@/app/api/v1/vpn/shares/[id]/route";
import { GET as shares } from "@/app/api/v1/vpn/shares/route";
import { OwnDevicesRow, OwnDevicesSwitch } from "@/components/vpn/at-computer";
import { ThroughHome } from "@/components/vpn/through-home";
import { Said } from "@/design";
import { clock } from "@/lib/phones";
import { amountOf, isWhereNotOffered, thisDevice, VPN_SHARES, whyNoFile, type VpnComputer, type VpnDevice, type VpnHome } from "@/lib/vpn";
import { mainDevice, wayOf, wordsOf } from "@/lib/vpn-ways";

import { settles } from "./settles";

vi.mock("next/navigation", () => ({ useRouter: () => ({ push: vi.fn(), replace: vi.fn() }), usePathname: () => "/use/vpn" }));
vi.mock("@/lib/auth", () => ({ auth: vi.fn(async () => ({ user: { id: "a-person", email: "ada@example.org" } })) }));

const STUDY = "22222222-2222-4222-8222-222222222222";
const study = (part: Partial<VpnComputer> = {}): VpnComputer => ({ id: STUDY, name: "Study", system: "windows", there: true, yes: true, offered: true, ...part });
const phone = (part: Partial<VpnDevice> = {}): VpnDevice => ({
  id: "44444444-4444-4444-8444-444444444444",
  computer: STUDY,
  computer_name: "Study",
  name: "My iPhone",
  made_at: "2026-12-27T10:00:00Z",
  used_at: null,
  today: 0,
  ...part,
});

let home: VpnHome | null;
let asked: string[];
const fetched = vi.fn(async (url: string, init: RequestInit = {}) => {
  const method = init.method ?? "GET";
  asked.push(`${method} ${new URL(url, "http://localhost").pathname}`);
  if (method === "DELETE") {
    home = { ...home!, devices: [] };
    return new Response(null, { status: 204 });
  }
  return home ? Response.json(home) : new Response(null, { status: 503 });
});

const IPHONE = { userAgent: "Mozilla/5.0 (iPhone; CPU iPhone OS 26_1 like Mac OS X)", platform: "iPhone", maxTouchPoints: 5 };
const MAC = { userAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)", platform: "MacIntel", maxTouchPoints: 0 };
const WINDOWS = { userAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64)", platform: "Win32", maxTouchPoints: 0 };
const on = (device: typeof IPHONE) => {
  for (const [name, value] of Object.entries(device)) Object.defineProperty(navigator, name, { configurable: true, get: () => value });
};
/** Midnight in UTC, on the clock of whoever reads it. */
const midnight = () => {
  const now = new Date();
  return clock(new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate() + 1)).toISOString());
};
const BEFORE = "2026-12-27T01:00:00Z";
const AWAY = "take the settings away on it: Settings, General, “VPN & Device Management”";
const isAt = (timeZone: string) => vi.spyOn(Intl, "DateTimeFormat").mockReturnValue({ resolvedOptions: () => ({ timeZone }) } as Intl.DateTimeFormat);
const render = (page: React.ReactNode) => draw(<Said>{page}</Said>);
const heading = () => screen.findByRole("heading", { level: 1 });
const button = (name: string, inside: HTMLElement = document.body) => within(inside).queryByRole("button", { name });

beforeEach(() => {
  asked = [];
  home = { on: true, not_offered_in: ["AE", "OM"], gb_a_day: 10, computers: [study()], devices: [] };
  vi.stubGlobal("fetch", fetched);
  on(IPHONE);
  isAt("Europe/Berlin"); // whoever runs this can sit in a country of the list
  Object.assign(HTMLDialogElement.prototype, {
    showModal(this: HTMLDialogElement) {
      this.open = true;
    },
    close(this: HTMLDialogElement) {
      this.open = false;
    },
  });
  window.history.replaceState(null, "", "/use/vpn");
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  for (const name of Object.keys(IPHONE)) Reflect.deleteProperty(navigator, name);
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  vi.unstubAllEnvs();
});

describe("how it stands with a device", () => {
  const now = () => new Date().toISOString();
  const spent = { today: 10e9 };
  // What lasts longest is said first, whatever else there is.
  it.each<[string, Partial<VpnComputer> | null, Partial<VpnDevice>, string, string | undefined]>([
    ["can", {}, {}, "My iPhone can go through Study.", undefined],
    ["can", {}, { used_at: BEFORE, today: 10e9 - 1 }, "My iPhone can go through Study.", undefined],
    ["now", {}, { used_at: "now" }, "My iPhone goes through Study.", undefined],
    // A line that is open says more than a report that is late.
    ["now", { there: false }, { used_at: "now" }, "My iPhone goes through Study.", undefined],
    ["shut", { yes: false }, { used_at: "now" }, "Study lets nobody out right now.", "Study lets nobody out right now"],
    ["asleep", { yes: false, there: false }, { used_at: "now" }, "Study is asleep.", "Study is asleep"],
    ["used-up", {}, { used_at: "now", ...spent }, "My iPhone has used its 10 GB of today.", "its 10 GB begin anew at "],
    ["used-up", { yes: false, there: false }, spent, "My iPhone has used its 10 GB of today.", "its 10 GB begin anew at "],
    ["not-offered", { offered: false }, spent, "We do not offer the VPN where Study is.", "we do not offer the VPN where Study is"],
    ["gone", null, spent, "Old name is not in your account any more.", "its computer is not in your account any more"],
  ])("%s: %o, %o", (way, computer, device, title, none) => {
    const vpn = { gb_a_day: 10, computers: computer ? [study(computer)] : [] };
    const d = phone({ computer_name: "Old name", ...device, ...(device.used_at === "now" && { used_at: now() }) });
    const words = wordsOf(d, vpn);
    expect([wayOf(d, vpn), words.title]).toEqual([way, title]);
    if (!none) return expect(words).toEqual({ title });
    expect(words.none).toBe(way === "used-up" ? none + midnight() : none);
    // Whoever has no internet reads until when, and how to get it back.
    expect(words.lead).toContain("no internet until ");
    expect(words.lead).toContain(AWAY);
  });

  it("speaks of the one that has used up its day, and else of the one that was used last", () => {
    const vpn = { gb_a_day: 10, computers: [study()] };
    const a = phone({ id: "a", used_at: BEFORE });
    const b = phone({ id: "b", used_at: now() });
    const added = phone({ id: "c", made_at: "2026-12-27T02:00:00Z" });
    expect(mainDevice([], vpn)).toBeUndefined();
    expect(mainDevice([a, b], vpn)).toBe(b);
    expect(mainDevice([a, added], vpn)).toBe(added);
    expect(mainDevice([b, { ...a, ...spent }], vpn)?.id).toBe("a");
  });
});

describe("the page", () => {
  const says = async (title: string) => waitFor(async () => expect(await heading()).toHaveTextContent(title));
  const offersNothing = () => {
    expect(document.querySelector("form")).toBeNull();
    expect(button("Get the settings file")).toBeNull();
  };

  it("says that it is not open, and offers no more than a mail", async () => {
    home = { on: false };
    render(<ThroughHome />);
    await says("This is not open yet.");
    expect(screen.getByRole("link", { name: "Tell me when" })).toHaveAttribute("href", "/soon/vpn");
    offersNothing();
  });

  it.each<[string, string, VpnHome]>([
    ["it is not open", "This is not open yet.", { on: false }],
    ["they have no computer", "First connect a computer at home.", { on: true, computers: [] }],
    ["it is not offered there", "We do not offer the VPN where your computer is.", { on: true, computers: [study({ offered: false })] }],
    ["it goes", "My iPhone can go through Study.", { on: true, gb_a_day: 10, computers: [study()], devices: [phone()] }],
  ])("tells whoever we have stopped why, when %s", async (_, title, is) => {
    home = { ...is, stopped: { reason: "It sent spam", stopped_at: BEFORE } };
    render(<ThroughHome />);
    await says(title);
    const told = screen.getByText("We have stopped your VPN over the computers of others").closest("div");
    expect(told).toHaveTextContent("The reason: It sent spam.");
    expect(told).toHaveTextContent("Through your own computer at home you can still go.");
    cleanup();
    home = { ...is, stopped: null };
    render(<ThroughHome />);
    await says(title);
    expect(screen.queryByText(/We have stopped/)).toBeNull();
  });

  it("asks nobody in a country that forbids it, by the device and by the computer", async () => {
    isAt("Asia/Muscat");
    render(<ThroughHome />);
    await says("We do not offer the VPN where you are.");
    offersNothing();
    cleanup();
    isAt("Europe/Berlin");
    home!.computers = [study({ offered: false })];
    render(<ThroughHome />);
    await says("We do not offer the VPN where your computer is.");
    offersNothing();
  });

  it("lets somebody who is there now end what he has", async () => {
    isAt("Asia/Muscat");
    home!.devices = [phone()];
    render(<ThroughHome />);
    await says("We do not offer the VPN where you are.");
    offersNothing();
    expect(button("End it My iPhone")).toBeInTheDocument();
  });

  it("needs a computer, and then the yes at it", async () => {
    home!.computers = [];
    render(<ThroughHome />);
    await says("First connect a computer at home.");
    expect(screen.getByRole("link", { name: "Connect a computer" })).toHaveAttribute("href", "/macs/new");
    cleanup();
    home!.computers = [study({ yes: false }), study({ id: "b", name: "Mac mini", system: "mac", yes: false }), study({ id: "c", name: "Laptop", there: false, yes: false })];
    render(<ThroughHome />);
    await says("Say yes at your computer.");
    const list = screen.getByRole("list", { name: "Computers" });
    // What stands at the icon (installer/macos/statusbar), and where the installers put the program.
    expect(list).toHaveTextContent('PowerShell as administrator and run this line:& "$env:ProgramFiles\\iogrid\\iogridd.exe" configure --own-devices yes');
    expect(list).toHaveTextContent("Press the ioGrid sign at the top of its screen, then “Choose what this Mac does for others”.");
    expect(list).toHaveTextContent("It is silent.");
    offersNothing();
    cleanup();
    home!.computers = [study({ system: "linux", yes: false })];
    render(<ThroughHome />);
    await says("Say yes at your computer.");
    expect(screen.getByRole("listitem")).toHaveTextContent("Run this line on it:iogridd configure --own-devices yes");
  });

  it("does not ask for a yes at a computer that sleeps", async () => {
    home!.computers = [study({ yes: false, there: false })];
    render(<ThroughHome />);
    await says("Study is asleep.");
    expect(document.body).toHaveTextContent("Wake it first. Then say yes at it: only the computer itself can say it");
    cleanup();
    home!.computers.push(study({ id: "b", name: "Laptop", yes: false, there: false }));
    render(<ThroughHome />);
    await says("Your computers are asleep.");
    offersNothing();
  });

  it("says that the computer of the device sleeps, also when another one is ready", async () => {
    home!.devices = [phone({ used_at: BEFORE })];
    home!.computers = [study({ yes: false, there: false })];
    render(<ThroughHome />);
    await says("Study is asleep.");
    expect(document.body).toHaveTextContent(`My iPhone has no internet until then, or until you ${AWAY}.`);
    expect(document.body, "the yes may well stand").not.toHaveTextContent(/say it|This page goes on by itself/);
    expect(screen.getByRole("list", { name: "Devices" })).toHaveTextContent("No internet now: Study is asleep. Through Study.");
    offersNothing();
    cleanup();
    home!.computers.unshift(study({ id: "b", name: "Laptop" }));
    render(<ThroughHome />);
    await says("Study is asleep.");
    expect(document.querySelector(".field.night")).not.toHaveClass("on");
    expect(new FormData(document.querySelector("form")!).get("computer")).toBe("b");
  });

  it("asks again at a computer that is awake and lets nobody out", async () => {
    home!.devices = [phone({ used_at: BEFORE })];
    home!.computers = [study({ id: "b", name: "Laptop" }), study({ yes: false }), study({ id: "c", name: "Mac mini", yes: false })];
    render(<ThroughHome />);
    await says("Study lets nobody out right now.");
    expect(within(screen.getByRole("list", { name: "Computers" })).getAllByRole("listitem").map((li) => li.querySelector("b")!.textContent)).toEqual(["Study"]);
  });

  it("says before and after it what the end of the gigabytes means", async () => {
    render(<ThroughHome />);
    await says("Study is ready.");
    expect(document.body).toHaveTextContent(`Each device has 10 GB a day. When they are used up, it has no internet until a new day begins at ${midnight()}.`);
    expect(document.body).toHaveTextContent("What if the 10 GB of a day are used up?");
    expect(document.body).toHaveTextContent("A device that you add after you have ended another one today goes on with what that one had left.");
    cleanup();
    home!.devices = [phone({ id: "x", name: "iPad", used_at: new Date().toISOString() }), phone({ used_at: BEFORE, today: 10e9 })];
    render(<ThroughHome />);
    await says("My iPhone has used its 10 GB of today.");
    expect(document.querySelector(".field.night")).toHaveTextContent(`It has no internet until ${midnight()}, or until you ${AWAY}.`);
    expect(document.querySelector(".field.night")).not.toHaveTextContent("it costs nothing");
    expect(document.querySelector(".field.night")).not.toHaveClass("on");
  });

  it("says beside the button that our server sees the names, and what is kept", async () => {
    render(<ThroughHome />);
    const get = await screen.findByRole("button", { name: "Get the settings file" });
    expect(get.closest("form")).toHaveTextContent("Everything passes our server. It sees the names of the websites, and writes none of them down.");
    const more = screen.getByText("What does ioGrid see?").closest("details");
    expect(more).toHaveTextContent("the server sees which websites and apps your device connects to");
    expect(more).toHaveTextContent("We keep the name that you gave the device, when it was last used, and how much went through it today.");
  });

  it("gives no file to the very computer that is at home", async () => {
    on(MAC);
    window.history.replaceState(null, "", "/use/vpn#no_line");
    home!.computers = [study({ name: "Mac mini", system: "mac" })];
    render(<ThroughHome />);
    await says("Mac mini is ready.");
    offersNothing();
    expect(screen.getByRole("heading", { name: "Now add your iPhone or iPad" })).toBeInTheDocument();
    expect(document.body).toHaveTextContent("Mac mini is the computer at home, and never goes out through itself.");
    expect(screen.getByRole("alert"), "what came back with the address").toHaveTextContent("This computer does not answer right now.");
    fireEvent.click(button("This is another Mac")!);
    expect(new FormData(document.querySelector("form")!).get("computer")).toBe(STUDY);
    expect(document.querySelector("form")).toHaveTextContent("Not on Mac mini: a computer never goes out through itself.");
    cleanup();
    // Through a PC it may go, and a Mac that may be itself is not in the list before somebody says that it is not.
    home!.computers.push(study({ id: "b", name: "PC" }));
    render(<ThroughHome />);
    await says("Mac mini is ready.");
    expect(new FormData(document.querySelector("form")!).get("computer")).toBe("b");
    expect(document.querySelector("form")).toHaveTextContent("Mac mini is not offered here: a computer never goes out through itself.");
    fireEvent.click(button("This is another Mac")!);
    expect(screen.getAllByRole("radio")).toHaveLength(2);
    cleanup();
    on(IPHONE);
    render(<ThroughHome />);
    await says("Mac mini is ready.");
    expect(screen.getAllByRole("radio")).toHaveLength(2);
    expect(document.body).not.toHaveTextContent("never goes out through itself");
  });

  it("lets somebody end what went through a computer that is gone", async () => {
    home!.computers = [];
    home!.devices = [phone()];
    render(<ThroughHome />);
    await says("Study is not in your account any more.");
    expect(document.body).toHaveTextContent(`My iPhone has no internet until you ${AWAY}.`);
    expect(screen.getByRole("link", { name: "Connect a computer" })).toBeInTheDocument();
    expect(button("End it My iPhone")).toBeInTheDocument();
  });

  it("gives the file as the answer to a form, and never to a script", async () => {
    render(<ThroughHome />);
    await says("Study is ready.");
    const form = document.querySelector("form")!;
    expect(form).toHaveAttribute("action", "/api/v1/vpn/home/devices");
    expect(form.method).toBe("post");
    const name = screen.getByLabelText("What is it called?");
    expect(name).toHaveValue("My iPhone");
    fireEvent.change(name, { target: { value: " " } });
    expect(fireEvent.submit(form)).toBe(false);
    expect(screen.getByRole("alert")).toHaveTextContent("Give it a name first.");
    fireEvent.change(name, { target: { value: "Pocket" } });
    // Then the browser does it, and nothing of ours.
    expect(fireEvent.submit(form)).toBe(true);
    expect([...new FormData(form).entries()]).toEqual([["name", "Pocket"], ["computer", STUDY]]);
    expect(screen.getByText("Now install it.").closest("[role=status]")).toHaveTextContent("Profile Downloaded");
    expect(asked.every((a) => a === "GET /api/v1/vpn/home")).toBe(true);
  });

  it("asks again when the file has come, and no more once the page is left", async () => {
    render(<ThroughHome />);
    await says("Study is ready.");
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    expect(asked).toHaveLength(1);
    fireEvent.submit(document.querySelector("form")!);
    await act(async () => void vi.advanceTimersByTime(2_500));
    expect(asked).toHaveLength(2);
    fireEvent.submit(document.querySelector("form")!);
    cleanup();
    vi.advanceTimersByTime(60_000);
    expect(asked).toHaveLength(2);
  });

  it("lets one choose between two computers", async () => {
    home!.computers = [study(), study({ id: "b", name: "Mac mini" }), study({ id: "c", name: "Laptop", yes: false })];
    render(<ThroughHome />);
    await says("Study is ready.");
    expect(screen.getAllByRole("radio")).toHaveLength(2);
    fireEvent.click(screen.getByRole("radio", { name: "Mac mini" }));
    expect(new FormData(document.querySelector("form")!).get("computer")).toBe("b");
  });

  it("says why there was no file, once", async () => {
    window.history.replaceState(null, "", "/use/vpn#no_line");
    render(<ThroughHome />);
    expect(await screen.findByRole("alert")).toHaveTextContent("This computer does not answer right now.");
    expect(window.location.hash).toBe("");
  });

  it("sends whoever is at another device to the right one", async () => {
    on(WINDOWS);
    render(<ThroughHome />);
    await says("Study is ready.");
    expect(screen.getByText(/Open this page on the iPhone, iPad or Mac itself/)).toBeInTheDocument();
    offersNothing();
  });

  it("shows what goes through, and ends it after a question", async () => {
    home!.devices = [phone({ used_at: new Date().toISOString(), today: 1.24e9 })];
    render(<ThroughHome />);
    await says("My iPhone goes through Study.");
    expect(document.querySelector(".field.night")).toHaveClass("on");
    expect(screen.getByRole("list", { name: "Devices" })).toHaveTextContent("1.2 GB of 10 GB today.");
    fireEvent.click(button("End it My iPhone")!);
    const sheet = screen.getByRole("dialog");
    await settles(button("End it", sheet)!);
    await act(async () => void fireEvent.click(button("End it", sheet)!));
    expect(asked).toContain("DELETE /api/v1/vpn/home/devices/44444444-4444-4444-8444-444444444444");
    await says("Study is ready.");
    expect(screen.getByText("My iPhone does not go through your home any more.")).toBeInTheDocument();
  });

  it("is honest when nobody answers", async () => {
    home = null;
    render(<ThroughHome />);
    expect(await screen.findByRole("alert")).toHaveTextContent("We cannot reach ioGrid.");
  });
});

describe("at the computer", () => {
  it("has one line, and only where the VPN is offered", async () => {
    home!.devices = [phone(), phone({ id: "x", name: "iPad" }), phone({ id: "y", name: "Other", computer: "b" })];
    render(<OwnDevicesRow computer={STUDY} />);
    expect(await screen.findByRole("listitem")).toHaveTextContent("On, for My iPhone, iPad.");
    for (const [there, line] of [[true, /Off\. You can switch it on at the computer itself\..*Off$/], [false, /It is silent, so nobody goes out through it now\..*My devices$/]] as const) {
      cleanup();
      home = { ...home!, computers: [study({ yes: false, there })] };
      render(<OwnDevicesRow computer={STUDY} />);
      expect(await screen.findByRole("listitem")).toHaveTextContent(line);
    }
    cleanup();
    for (const nothing of [{ on: false }, { ...home!, computers: [study({ offered: false })] }]) {
      home = nothing;
      asked = [];
      render(<OwnDevicesRow computer={STUDY} />);
      await waitFor(() => expect(asked).toHaveLength(1));
      await act(async () => undefined);
      expect(screen.queryByRole("listitem")).toBeNull();
      cleanup();
    }
  });

  it("has a switch at the computer itself", () => {
    const press = vi.fn();
    render(<OwnDevicesSwitch on={false} onSwitch={press} />);
    fireEvent.click(screen.getByRole("switch"));
    expect(press).toHaveBeenCalledWith(true);
  });
});

describe("the words", () => {
  it("knows devices, places, reasons and amounts", () => {
    expect(thisDevice(IPHONE)).toBe("iPhone");
    expect(thisDevice({ userAgent: "Macintosh", platform: "MacIntel", maxTouchPoints: 5 })).toBe("iPad");
    expect(thisDevice({ userAgent: "Macintosh", platform: "MacIntel", maxTouchPoints: 0 })).toBe("Mac");
    expect(thisDevice(WINDOWS)).toBeNull();
    // Every country that the server names by itself has its hours here (coordinator/shared/ownhome).
    for (const [country, zone] of [["AE", "Asia/Dubai"], ["BY", "Europe/Minsk"], ["CN", "Asia/Shanghai"], ["IQ", "Asia/Baghdad"], ["IR", "Asia/Tehran"], ["KP", "Asia/Pyongyang"], ["MM", "Asia/Yangon"], ["OM", "Asia/Muscat"], ["RU", "Europe/Moscow"], ["TM", "Asia/Ashgabat"]] as const) {
      expect(isWhereNotOffered([country], zone)).toBe(true);
      expect(isWhereNotOffered(["FR"], zone)).toBe(false);
      expect(isWhereNotOffered([country], "Europe/Berlin")).toBe(false);
    }
    expect(whyNoFile("")).toBeUndefined();
    expect(whyNoFile("#<b>")).toBeUndefined();
    expect(whyNoFile("#something_else")).toBe("That did not work. Try it once more.");
    expect([0, 5, 340e6, 1.24e9].map(amountOf)).toEqual(["0 MB", "less than 1 MB", "340 MB", "1.2 GB"]);
  });
});

describe("the way of the file", () => {
  let sent: { url: string; init: RequestInit }[];
  let answer: () => Response;
  beforeEach(() => {
    sent = [];
    vi.stubEnv("IOGRID_GATEWAY_BFF_URL", "http://bff");
    vi.stubEnv("IOGRID_SERVICE_TOKEN", "s3cret");
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string, init: RequestInit) => {
        sent.push({ url, init });
        return answer();
      }),
    );
  });
  const post = (headers: Record<string, string>, body = new URLSearchParams({ computer: STUDY, name: "My iPhone" })) =>
    POST(new NextRequest("http://localhost/api/v1/vpn/home/devices", { method: "POST", headers: { "content-type": "application/x-www-form-urlencoded", ...headers }, body: body.toString() }));

  it("passes the file on and keeps nothing", async () => {
    answer = () => new Response("<the file>", { status: 201, headers: { "content-type": "application/x-apple-aspen-config", "content-disposition": "attachment", "x-inside": "1" } });
    const got = await post({ "sec-fetch-site": "same-origin" });
    expect(got.status).toBe(200);
    expect(await got.text()).toBe("<the file>");
    expect(Object.fromEntries(got.headers)).toEqual({
      "cache-control": "no-store",
      "content-disposition": "attachment",
      "content-type": "application/x-apple-aspen-config",
      "x-content-type-options": "nosniff",
    });
    expect(sent[0]!.url).toBe("http://bff/api/v1/vpn/home/devices");
    expect(JSON.parse(String(sent[0]!.init.body))).toEqual({ computer: STUDY, name: "My iPhone" });
  });

  it("goes back to the page with a reason, and with nothing that somebody could put there", async () => {
    for (const [body, where] of [
      [{ error: "no_line" }, "/use/vpn#no_line"],
      [{ code: "vpn_off" }, "/use/vpn#vpn_off"],
      [{ error: "//evil.example" }, "/use/vpn#failed"],
    ] as const) {
      answer = () => Response.json(body, { status: 409 });
      const got = await post({ "sec-fetch-site": "same-origin" });
      expect([got.status, got.headers.get("location")]).toEqual([303, where]);
    }
    answer = () => new Response("<html>", { status: 502 });
    expect((await post({ "sec-fetch-site": "same-origin" })).headers.get("location")).toBe("/use/vpn#failed");
  });

  it("makes none for another website", async () => {
    const others: Record<string, string>[] = [{ "sec-fetch-site": "cross-site" }, { "sec-fetch-site": "same-site" }, { origin: "https://evil.example", host: "localhost" }];
    for (const headers of others) {
      expect((await post(headers)).status).toBe(303);
    }
    expect(sent).toHaveLength(0);
  });

  it("asks and ends by the same path", async () => {
    answer = () => Response.json({ on: false });
    expect(await (await GET(new NextRequest("http://localhost/api/v1/vpn/home"))).json()).toEqual({ on: false });
    answer = () => new Response(null, { status: 204 });
    expect((await DELETE(new NextRequest(`http://localhost/api/v1/vpn/home/devices/${STUDY}`, { method: "DELETE" }))).status).toBe(204);
    expect(sent.map((s) => s.url)).toEqual(["http://bff/api/v1/vpn/home", `http://bff/api/v1/vpn/home/devices/${STUDY}`]);
  });

  it("asks who uses a home, and ends that, by the same path", async () => {
    answer = () => Response.json({ on: false });
    expect(await (await shares(new NextRequest(`http://localhost${VPN_SHARES}`))).json()).toEqual({ on: false });
    answer = () => new Response(null, { status: 204 });
    const one = `${VPN_SHARES}/${STUDY}`;
    expect((await endShare(new NextRequest(`http://localhost${one}`, { method: "DELETE" }))).status).toBe(204);
    expect(sent.map((s) => s.url)).toEqual([`http://bff${VPN_SHARES}`, `http://bff${one}`]);
  });
});
