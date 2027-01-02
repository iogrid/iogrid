/** What changes on the pages on the day when a version is out and its settings are switched on, one by one and all together. */
import "@testing-library/jest-dom/vitest";
import { cleanup, render, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import HelpPage from "@/app/help/page";
import InstallPage from "@/app/install/page";
import SoonPage from "@/app/soon/[what]/page";
import VpnPage from "@/app/vpn/page";
import { MacSteps } from "@/outside/mac-steps";

vi.mock("next/headers", () => ({ headers: async () => new Headers(), cookies: async () => ({ getAll: () => [] }) }));
vi.mock("@/lib/auth", () => ({ auth: async () => null }));

const LATEST = "https://releases.example.org/latest";
const DAY = {
  IOGRID_MAC_VPN_DOWNLOAD_URL: `${LATEST}/iogrid-vpn.pkg`,
  IOGRID_MAC_VPN_UPDATES_ITSELF: "true",
  IOGRID_WINDOWS_VPN_DOWNLOAD_URL: `${LATEST}/iogrid-vpn-windows-x64.msi`,
  IOGRID_LINUX_VPN_HAS_SIGN: "true",
  IOGRID_CONTAINER_FOLDER_URL: `${LATEST}/`,
  IOGRID_VPN_CONTAINER_FOLDER_URL: `${LATEST}/`,
};

const shown = (page: React.ReactElement) => {
  cleanup();
  return render(page).container;
};

beforeEach(() => vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new TypeError("offline"))));
afterEach(() => {
  cleanup();
  vi.unstubAllEnvs();
  vi.unstubAllGlobals();
});

describe("the VPN of a Mac that fetches its next version itself", () => {
  it.each(["", "false", "yes"])("is not promised while the setting is %j", (value) => {
    vi.stubEnv("IOGRID_MAC_VPN_UPDATES_ITSELF", value);
    expect(shown(<MacSteps />)).not.toHaveTextContent(/new versions|no number/i);
  });

  it("stands under the steps, with what somebody does who has an older one", () => {
    vi.stubEnv("IOGRID_MAC_VPN_UPDATES_ITSELF", "true");
    const page = shown(<MacSteps />);
    expect(page).toHaveTextContent("New versions come by themselves");
    expect(page).toHaveTextContent("The menu shows its number beside “ioGrid VPN”.");
    expect(page).toHaveTextContent("If there is no number, yours is an older one: download the package and open it over the old one, this one time.");
  });
});

describe("help", () => {
  it("names the program on a desktop with Linux only when the package brings it", () => {
    expect(shown(<HelpPage />)).toHaveTextContent("On Linux, “iogrid-vpn places” shows them all");
    vi.stubEnv("IOGRID_LINUX_VPN_HAS_SIGN", "true");
    expect(shown(<HelpPage />)).toHaveTextContent("On Linux, open “ioGrid VPN” from your programs. In a terminal there, “iogrid-vpn places” shows them all");
  });
});

describe("with every setting of the day switched on", () => {
  beforeEach(() => Object.entries(DAY).forEach(([name, value]) => vi.stubEnv(name, value)));

  const pages = async () => ({
    "/vpn for a Mac": shown(await VpnPage({ searchParams: Promise.resolve({ on: "mac" }) })).cloneNode(true) as HTMLElement,
    "/vpn for Linux": shown(await VpnPage({ searchParams: Promise.resolve({ on: "linux" }) })).cloneNode(true) as HTMLElement,
    "/install": shown(await InstallPage({ searchParams: Promise.resolve({}) })).cloneNode(true) as HTMLElement,
    "/soon/vpn": shown(await SoonPage({ params: Promise.resolve({ what: "vpn" }) })).cloneNode(true) as HTMLElement,
    "/help": shown(<HelpPage />).cloneNode(true) as HTMLElement,
  });

  it("no page says that something is still to come which is there", async () => {
    for (const [where, page] of Object.entries(await pages())) {
      expect(page, where).not.toHaveTextContent(/a command today|comes next|switch on the desktop (?:is )?com/i);
      expect(page, where).not.toHaveTextContent(/\b(?:Windows|Mac|Linux)\b[^.]{0,20}(?:is coming|comes later)/);
    }
  });

  it("says of each computer how its new versions come", async () => {
    const all = await pages();
    expect(all["/vpn for a Mac"].querySelector("#mac")).toHaveTextContent("New versions come by themselves");
    expect(all["/vpn for Linux"].querySelector("#linux")).toHaveTextContent("new versions come with the updates of your system");
    expect(all["/vpn for Linux"].querySelector("#containers")).toHaveTextContent("New versions of the VPN come by themselves.");
    expect(within(all["/install"]).getByText(/^It shares the internet of your home/)).toHaveTextContent("New versions come by themselves.");
  });
});
