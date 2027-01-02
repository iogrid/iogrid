/** The VPN on a computer, as /vpn says it: word for word what our repositories and programs have. */
import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { readFileSync } from "node:fs";
import path from "node:path";
import { afterEach, describe, expect, it, vi } from "vitest";

import InstallPage from "@/app/install/page";
import SoonPage from "@/app/soon/[what]/page";
import VpnPage from "@/app/vpn/page";
import { deviceOf, whatIsHere } from "@/lib/vpn";
import { LinuxSteps } from "@/outside/linux-steps";
import { MacSteps } from "@/outside/mac-steps";
import { WindowsSteps } from "@/outside/windows-steps";

vi.mock("next/headers", () => ({ headers: async () => new Headers(), cookies: async () => ({ getAll: () => [] }) }));
vi.mock("@/lib/auth", () => ({ auth: async () => null }));

const repo = (file: string) => readFileSync(path.join(process.cwd(), "..", file), "utf8");
const README = repo("installer/README.md");
const TRIED = repo("installer/test/linux-repo.sh");
const VPN = repo("vpn/README.md");
/** What somebody is told to type after the name of the program. */
const wordsOf = (page: Element) => new Set([...page.querySelectorAll("code, pre")].flatMap((one) => /^iogrid-vpn ([a-z-]+)/.exec(one.textContent!)?.[1] ?? []));
const blocks = (page: Element) => [...page.querySelectorAll("pre")].map((pre) => pre.textContent!);

/** How wide and high a webp of public/ is. */
const sizeOf = (src: string) => {
  const file = readFileSync(path.join(process.cwd(), "public", src));
  expect(file.toString("latin1", 8, 16)).toBe("WEBPVP8X");
  return [24, 27].map((at) => file.readUIntLE(at, 3) + 1);
};

afterEach(() => {
  cleanup();
  vi.unstubAllEnvs();
  vi.unstubAllGlobals();
});

describe("the command for Linux", () => {
  it("takes our signed repository as the installer's README has it, and as its test tries it", () => {
    const [debian, fedora, signIn, on, ...more] = blocks(render(<LinuxSteps />).container);
    expect(more).toEqual([]);
    for (const [block, file, name] of [
      [debian!, "/etc/apt/sources.list.d/iogrid.sources", "iogrid.sources"],
      [fedora!, "/etc/yum.repos.d/iogrid.repo", "iogrid.repo"],
    ]) {
      const line = `sudo curl -fsSLo ${file} https://releases.iogrid.org/latest/${name}`;
      expect(block).toContain(`${line} &&\n`);
      expect(README).toContain(line);
      expect(TRIED).toContain(`curl -fsSLo ${file} "$url/latest/${name}"`);
    }
    for (const [block, line] of [[debian!, "sudo apt install iogrid-vpn"], [fedora!, "sudo dnf install iogrid-vpn"]]) {
      expect(block!.endsWith(line!)).toBe(true);
      expect(README).toContain(line);
      expect(VPN).toContain("iogrid-vpn");
    }
    // The lists are read after the file with our address is there.
    expect(debian!.lastIndexOf("sudo apt update")).toBeGreaterThan(debian!.indexOf("curl -fsSLo"));
    expect([signIn, on]).toEqual(["iogrid-vpn sign-in", "iogrid-vpn on"]);
  });

  // A line that is copied alone would take the next one for the answer to a question for a password.
  it("is one command in each block", () => {
    for (const block of blocks(render(<LinuxSteps />).container)) {
      for (const line of block.split("\n").slice(0, -1)) expect(line, block).toMatch(/ &&$/);
    }
  });

  it("has the fingerprint of our key, the same as the README", () => {
    const page = render(<LinuxSteps />).container.textContent!;
    const key = /(?:[0-9A-F]{4} ){9}[0-9A-F]{4}/.exec(page)![0];
    expect(README.replaceAll(/\s/g, "")).toContain(key.replaceAll(" ", ""));
  });

  it("uses only words that the program knows, and says what it is today", () => {
    const page = render(<LinuxSteps />).container;
    const words = wordsOf(page);
    expect(words).toEqual(new Set(["sign-in", "on", "off", "places", "sign-out"]));
    for (const word of words) expect(VPN).toMatch(new RegExp(`^iogrid-vpn ${word}\\b`, "m"));
    expect(page).toHaveTextContent("It is a command today. The switch on the desktop comes next.");
  });

  it("steps back behind the panel once the package brings it, and stays for a terminal", async () => {
    vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new TypeError("offline")));
    const linux = async () => {
      cleanup();
      return render(await VpnPage({ searchParams: Promise.resolve({ on: "linux" }) })).container.querySelector<HTMLElement>("#linux")!;
    };
    const soon = async () => {
      cleanup();
      return render(await SoonPage({ params: Promise.resolve({ what: "vpn" }) })).container;
    };
    for (const value of ["", "false", "yes"]) {
      vi.stubEnv("IOGRID_LINUX_VPN_HAS_SIGN", value);
      const page = await linux();
      expect(page).toHaveTextContent("It is a command today.");
      expect(page).not.toHaveTextContent("Open “ioGrid VPN”");
      expect(page, "the command of today does not ask").not.toHaveTextContent("It asks first");
      expect(page.querySelector("img")).toBeNull();
      expect(await soon()).toHaveTextContent("A command today, from our signed repository.");
    }
    vi.stubEnv("IOGRID_LINUX_VPN_HAS_SIGN", "true");
    const page = await linux();
    // The two blocks of the repositories stay, and the third is no block any more.
    expect(blocks(page)).toHaveLength(2);
    expect(page).toHaveTextContent("Open “ioGrid VPN” from your programs. Your email, then the six digits from the mail. Then press the switch");
    expect(page).not.toHaveTextContent("It is a command today");
    expect(page).toHaveTextContent("It asks first, because the connection ends when the VPN goes on.");
    expect(wordsOf(page)).toEqual(new Set(["sign-in", "on", "off", "places", "sign-out"]));
    // The picture is there, in the size that the page keeps free for it.
    const img = page.querySelector("img")!;
    expect(sizeOf(img.getAttribute("src")!)).toEqual([img.width, img.height]);
    expect(await soon()).toHaveTextContent("With a switch on the desktop, from our signed repository.");
  });

  it("is copied with one click, and says so", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal("navigator", { ...window.navigator, clipboard: { writeText } });
    const page = render(<LinuxSteps />).container;
    fireEvent.click(within(page).getByRole("button", { name: /^Copy.*Fedora and Red Hat/ }));
    expect(await screen.findByText("Copied.")).toBeInTheDocument();
    expect(writeText).toHaveBeenCalledWith(blocks(page)[1]);
  });
});

describe("who sees it", () => {
  const open = async (query: { on?: string }) => render(await VpnPage({ searchParams: Promise.resolve(query) })).container;

  it("is whoever asks for it; all others have one line that leads there", async () => {
    vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new TypeError("offline")));
    const others = await open({});
    expect(others.querySelector("#linux")).toBeNull();
    expect(others).not.toHaveTextContent("iogrid-vpn");
    expect(within(others).getAllByRole("link", { name: /Linux/ }).map((a) => a.getAttribute("href"))).toEqual(["/vpn?on=linux#linux"]);
    cleanup();
    expect((await open({ on: "linux" })).querySelector("#linux")).toHaveTextContent("iogrid-vpn on");
    cleanup();

    const install = render(await InstallPage({ searchParams: Promise.resolve({}) })).container;
    expect(within(install.querySelector<HTMLElement>("#linux")!).getByRole("link", { name: /small package/ })).toHaveAttribute("href", "/vpn?on=linux#linux");
    cleanup();
    render(await SoonPage({ params: Promise.resolve({ what: "vpn" }) }));
    expect(screen.getByRole("link", { name: /^See how the VPN comes onto Linux|^See how.*Linux/ })).toHaveAttribute("href", "/vpn?on=linux#linux");
  });

  it.each([
    ["Mozilla/5.0 (X11; Ubuntu; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0", "Linux"],
    ["Mozilla/5.0 (X11; Linux aarch64) AppleWebKit/537.36 Chrome/141.0 Safari/537.36", "Linux"],
    ["Mozilla/5.0 (Linux; Android 16) AppleWebKit/537.36 Chrome/141.0 Mobile Safari/537.36", "Android"],
    ["Mozilla/5.0 (X11; CrOS x86_64 14541.0.0) AppleWebKit/537.36 Chrome/141.0 Safari/537.36", null],
    ["Mozilla/5.0 (Windows NT 10.0; Win64; x64)", "Windows"],
    ["Mozilla/5.0 (Windows Phone 10.0; Android 6.0.1) Mobile Safari/537.36", null],
    ["", null],
  ])("knows a device by its request: %j", (agent, device) => expect(deviceOf(agent)).toBe(device));

  it("takes a laptop with Linux and a touch screen for what it is", () => {
    expect(whatIsHere({ userAgent: "Mozilla/5.0 (X11; Linux x86_64) Firefox/140.0", platform: "Linux x86_64", maxTouchPoints: 10 })).toBe("Linux");
  });
});

it("names the button of the Mac as its menu does", () => {
  const menu = repo("installer/macos/statusbar/Sources/IogriddStatusbar/Window.swift");
  expect(menu).toContain("\"Uninstall ioGrid…\"");
  expect(render(<MacSteps />).container).toHaveTextContent("Choose “Uninstall ioGrid…” in its menu.");
});

// A computer signs in: it takes no month, and nothing there is free.
it.each([
  ["the Mac", <MacSteps key="mac" />],
  ["Windows", <WindowsSteps key="windows" />],
  ["the command of Linux", <LinuxSteps key="command" />],
  ["the desktop of Linux", <LinuxSteps key="desktop" sign />],
])("signs somebody in on %s, and says no more of it", (_, steps) => {
  const page = render(steps).container;
  expect(page).toHaveTextContent("Your email, then the six digits from the mail.");
  expect(page).not.toHaveTextContent(/month|free|your number|account/i);
});
