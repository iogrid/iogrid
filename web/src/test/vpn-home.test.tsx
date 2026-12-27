/** /use/vpn: the internet through one's own computer. With a made-up service. */
import { act, cleanup, fireEvent, render as draw, screen, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { NextRequest } from "next/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { DELETE } from "@/app/api/v1/vpn/home/devices/[id]/route";
import { POST } from "@/app/api/v1/vpn/home/devices/route";
import { GET } from "@/app/api/v1/vpn/home/route";
import { OwnDevicesRow, OwnDevicesSwitch } from "@/components/vpn/at-computer";
import { ThroughHome } from "@/components/vpn/through-home";
import { Said } from "@/design";
import { amountOf, isWhereNotOffered, ownIn, thisDevice, whyNoFile, withOwn, type VpnComputer, type VpnDevice, type VpnHome } from "@/lib/vpn";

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
const WINDOWS = { userAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64)", platform: "Win32", maxTouchPoints: 0 };
const on = (device: typeof IPHONE) => {
  for (const [name, value] of Object.entries(device)) Object.defineProperty(navigator, name, { configurable: true, get: () => value });
};
const isAt = (timeZone: string) => vi.spyOn(Intl, "DateTimeFormat").mockReturnValue({ resolvedOptions: () => ({ timeZone }) } as Intl.DateTimeFormat);
const render = (page: React.ReactNode) => draw(<Said>{page}</Said>);
const heading = () => screen.findByRole("heading", { level: 1 });
const button = (name: string, inside: HTMLElement = document.body) => within(inside).queryByRole("button", { name });

beforeEach(() => {
  asked = [];
  home = { on: true, not_offered_in: ["AE", "OM"], gb_a_day: 10, computers: [study()], devices: [] };
  vi.stubGlobal("fetch", fetched);
  on(IPHONE);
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
  for (const name of Object.keys(IPHONE)) Reflect.deleteProperty(navigator, name);
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  vi.unstubAllEnvs();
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

  it("asks nobody in a country that forbids it, by the device and by the computer", async () => {
    isAt("Asia/Muscat");
    render(<ThroughHome />);
    await says("We do not offer the VPN where you are.");
    offersNothing();
    cleanup();
    vi.restoreAllMocks();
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
    expect(list).toHaveTextContent("iogridd configure --own-devices yes");
    expect(list).toHaveTextContent("Press the ioGrid sign");
    expect(list).toHaveTextContent("It is silent.");
    offersNothing();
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

  it("asks a program of before nothing that it does not know", () => {
    const address = "http://127.0.0.1:7777/connect#s=1";
    expect(ownIn("#v=1&own=on")).toBe(true);
    expect(ownIn("#v=1&own=off")).toBe(false);
    expect(ownIn("#v=1")).toBeUndefined();
    expect(withOwn(address, undefined, true)).toBe(address);
    expect(withOwn(address, false, true)).toBe(`${address}&own=on`);
    expect(withOwn(address, true, false)).toBe(`${address}&own=off`);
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
    // Every country that the server names by itself has its hours here (internal/vpn/country.go).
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
});
