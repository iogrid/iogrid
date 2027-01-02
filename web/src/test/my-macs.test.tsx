/**
 * My computers: what each does now and why, what it earned, and what its owner can do with it from any device. The
 * answers are those of today's services, put together as the server of the website does it.
 */
import fs from "node:fs";
import path from "node:path";
import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Frame } from "@/components/layout/frame";
import { Macs } from "@/components/macs/macs";
import { ownerTermsVersion, TERMS_FOR_PROGRAMS } from "@/content/owner-terms";
import * as api from "@/lib/api";
import { ApiError, type ApiClient } from "@/lib/api";
import { CHANGES, machineName, PAUSED_HERE, UPDATES } from "@/lib/machine";
import type { EarningBuild, MachineProgram, OwnerTerms, ProviderRef } from "@/lib/types";
import { withHome } from "./home-answer";
import { settles } from "./settles";

const OWN = "22222222-2222-4222-8222-222222222222";
const HIS = { id: OWN as string | null, error: null as string | null, person: "11111111-1111-4111-8111-111111111111", all: [{ id: OWN, name: "sam", own: true }] };
let workspace = HIS;
vi.mock("@/lib/use-workspace", () => ({
  useWorkspace: () => workspace,
  useWorkspaceLink: () => (href: string) => href,
}));
const replace = vi.hoisted(() => vi.fn());
vi.mock("next/navigation", () => ({ useSearchParams: () => new URLSearchParams(), usePathname: () => "/macs", useRouter: () => ({ replace }) }));
vi.mock("next-auth/react", () => ({ signOut: vi.fn() }));

const MAC = "33333333-3333-4333-8333-333333333333";
const OTHER = "44444444-4444-4444-8444-444444444444";
const AT = `/api/v1/provide/machines/${MAC}`;
const grid = (n: number) => String(BigInt(Math.round(n * 1000)) * 1_000_000n);
const sum = (amount: number) => ({ amount: grid(amount), builds: 1 });
const ago = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString();

const mac = (more: Partial<ProviderRef> = {}): ProviderRef => ({
  id: { value: MAC },
  displayName: "Mac mini",
  status: "PROVIDER_STATUS_ACTIVE",
  lastSeenAt: ago(0),
  hostInfo: {
    platform: "PLATFORM_MACOS", architecture: "ARCHITECTURE_ARM64", totalMemoryMib: "24576", osVersion: "macOS 26.1", daemonVersion: "0.1.7",
    cpuModel: "Apple M4", cpuLogicalCores: 10,
  },
  capabilities: { supportedWorkloadTypes: ["WORKLOAD_TYPE_IOS_BUILD"], iosBuildEnabled: true, androidBuildEnabled: true },
  buildCheck: { checked: true },
  ...more,
});
/** So a Mac begins that has nothing ready yet (without_image in tart.rs). */
const FIRST = "preparing: this Mac has no image yet: ";
const small = { hostInfo: { ...mac().hostInfo, totalMemoryMib: "8192", daemonVersion: "0.1.9" }, capabilities: {} };
const older = (daemonVersion: string) => ({ ...small, hostInfo: { ...small.hostInfo, daemonVersion } });
const intel = { hostInfo: { ...mac().hostInfo, architecture: "ARCHITECTURE_AMD64" }, capabilities: {} };
const program = (more: Partial<MachineProgram> = {}): MachineProgram => ({
  version: "0.1.7", platform: "macos", state: "current", customers: 0, can: true, always: false, refused: false, ...more,
});
const wanted = { version: "0.1.8", go: false, now: false, what: "Phones start faster." };
const order = (more: object = {}) => ({ build_id: "b", provider_id: MAC, phone: true, minutes: 14, charged: grid(7), own: false, ...more });
const ran = (more: Partial<EarningBuild> = {}): EarningBuild => ({
  build_id: "r1", provider_id: MAC, phone: true, minutes: 40, amount: grid(8.67), paid: "0", payable: grid(8.67), waiting: "0", in_payout: "0",
  state: "payable", running: false, closed_at: ago(1), payable_from: ago(1), ...more,
});

let providers: ProviderRef[];
let running: object[];
let macs: Record<string, object>;
let programs: Record<string, MachineProgram> | undefined;
let builds: EarningBuild[];
let states: Record<string, object>;
let vpn: object;
let shares: object;
let terms: OwnerTerms | undefined;
const get = vi.fn(async (path: string) => {
  const [at, asked] = path.split("?");
  if (at === "/api/v1/provide/dashboard") {
    const id = new URLSearchParams(asked).get("provider_id") ?? providers[0]?.id?.value ?? "";
    return { has_provider: providers.length > 0, providers, running, macs, programs, terms, state: states[id] ?? null };
  }
  if (at === "/api/v1/vpn/home") return vpn;
  if (at === "/api/v1/vpn/shares") return shares;
  if (at === "/api/v1/provide/earnings/builds") return { builds, more: false };
  if (at === "/api/v1/provide/earnings") {
    return { network: "devnet", share: 85, earned: sum(78), held: sum(0), waiting: sum(8), payable: sum(70), in_payout: sum(0), paid: sum(0), stopped: false, payouts: [] };
  }
  throw new ApiError(503, "unavailable", "");
});
const post = vi.fn();
const del = vi.fn();

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: new Date(2026, 11, 26, 15, 0) });
  workspace = HIS;
  providers = [mac()];
  running = [];
  macs = { [MAC]: { cannot_build: "", hears: true } };
  programs = undefined;
  builds = [];
  states = {};
  vpn = { on: false };
  shares = { on: false };
  terms = undefined;
  post.mockResolvedValue({});
  del.mockResolvedValue(undefined);
  vi.spyOn(api, "browserApi").mockReturnValue({ get: withHome(get), post, del } as unknown as ApiClient);
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.restoreAllMocks();
  for (const mock of [get, post, del, replace]) mock.mockClear();
});

const passes = (ms = 0) => act(() => vi.advanceTimersByTimeAsync(ms));
async function open({ id, switches = true, homes = true }: { id?: string; switches?: boolean; homes?: boolean } = {}) {
  cleanup();
  render(
    <Frame me="Sam">
      <Macs id={id} switches={switches} version={ownerTermsVersion(switches, homes)} />
    </Frame>,
  );
  await passes();
  await passes();
}
const page = () => screen.getByRole("main");
const headline = () => screen.getByRole("heading", { level: 1 }).textContent!.replace(/\s+/g, " ").trim();
const button = (name: string | RegExp) => screen.getByRole("button", { name });
/** The one switch on the page of a Mac: on, it is shared; off is the pause of its owner. */
const shared = () => screen.queryByRole("switch", { name: "Share Mac mini" });
const share = async (on: boolean) => {
  expect(shared()!.getAttribute("aria-checked")).toBe(String(!on));
  await act(async () => {
    fireEvent.click(shared()!);
  });
};
const press = async (name: string | RegExp) => {
  await settles(button(name));
  fireEvent.click(button(name));
  await passes();
};
const said = () => screen.getAllByRole("status").map((s) => s.textContent);

describe("one Mac", () => {
  it("says what it does now, what it brings, and what it brought in this month", async () => {
    running = [order()];
    builds = [ran(), ran({ build_id: "r2", phone: false, minutes: 4, amount: grid(1.7), payable: "0", paid: grid(1.7), state: "paid" }), ran({ build_id: "x", provider_id: OTHER })];
    await open();
    expect(headline()).toBe("Mac mini is earning.");
    expect(page()).toHaveTextContent("+5.95 so far");
    expect(page()).toHaveTextContent("Somebody’s phone, 14 minutes so far.");
    // What runs now is in the sum too, and is on its way as what has not arrived.
    expect(screen.getByTestId("earned")).toHaveTextContent("16.32 GRID in December, 14.62 of it on its way");
    const list = within(screen.getByRole("list", { name: "What ran on it" })).getAllByRole("listitem").map((l) => l.textContent);
    expect(list).toEqual([
      "Somebody’s phoneNow, 14 minutes so far+5.95on its way",
      expect.stringMatching(/^Somebody’s phoneToday, (?:14|02):59(?: PM)?, 40 minutes\+8\.67on its way$/),
      expect.stringMatching(/^An app was builtToday, (?:14|02):59(?: PM)?, 4 minutes\+1\.7$/),
    ]);
    for (const word of [/provider/i, /customer/i, /machine/i, /bandwidth/i, /\bonline\b/i, /tokens/i, /battery/i]) expect(page()).not.toHaveTextContent(word);
  });

  it("does not count twice what the ledger has of a phone that runs", async () => {
    running = [order()];
    builds = [ran({ build_id: "b", minutes: 10, amount: grid(4.25), payable: grid(4.25), running: true })];
    await open();
    expect(screen.getByTestId("earned")).toHaveTextContent("5.95 GRID in December, on its way");
    expect(within(screen.getByRole("list", { name: "What ran on it" })).getAllByRole("listitem")).toHaveLength(1);
  });

  it("does not guess what it was when the service does not tell", async () => {
    builds = [ran({ phone: undefined }), ran({ build_id: "r2", phone: undefined, state: "own", amount: "0", payable: "0" }), ran({ build_id: "r3", state: "refunded", payable: "0" })];
    await open();
    expect(page()).toHaveTextContent("A phone or an app");
    expect(page()).toHaveTextContent(/A phone or an app of yours.*Yours: it brings nothing/);
    expect(page()).toHaveTextContent("Given back to who paid");
  });

  it("does not say 0 while nothing ran", async () => {
    await open();
    expect(headline()).toBe("Mac mini is ready.");
    expect(page()).toHaveTextContent("Nothing in December yet.");
    expect(page()).not.toHaveTextContent(/\b0 GRID/);
  });

  it("shows what it is", async () => {
    states[MAC] = { state: "SCHEDULER_STATE_ACTIVE", usage: { bandwidthUsedBytesThisMonth: "5000000000", cpuPercent: 1, memoryPercent: 7 } };
    await open();
    for (const fact of ["Apple M4, 10 processors", "24 GB", "macOS 26.1", "version 0.1.7", "1 % of its processors, 7 % of its memory", "4.7 GB", "phones and private apps may run on it"]) {
      expect(page()).toHaveTextContent(fact);
    }
    expect(screen.getByRole("link", { name: /See the list/ })).toHaveAttribute("href", "/macs/reports");
  });
});

it.each<[string, Partial<ProviderRef>, string]>([
  ["a Mac with another name, by its model", { displayName: "Kitchen", hostInfo: { ...mac().hostInfo, model: "Mac16,3" } }, "imac"],
  ["a computer with Linux", { displayName: "Kitchen", hostInfo: { platform: "PLATFORM_LINUX", model: "laptop" }, capabilities: {} }, "laptop"],
  ["an older program, by the name", { displayName: "Mac mini" }, "mini"],
])("draws %s", async (_, more, box) => {
  providers = [mac(more)];
  await open();
  expect(page().querySelector(".os.dev")).toHaveClass(box);
});

describe("what a Mac says of itself", () => {
  const linux = { hostInfo: { platform: "PLATFORM_LINUX" }, capabilities: { supportedWorkloadTypes: ["WORKLOAD_TYPE_BANDWIDTH"] } };
  it.each<[string, Partial<ProviderRef>, object | undefined, string, RegExp]>([
    ["getting ready", { buildCheck: {} }, { cannot_build: `${FIRST}fetching the image for Xcode 26.6 (34%)` }, "Mac mini is getting ready.",
      /an hour or more\. Leave it switched on and awake\..*Now: It loads macOS and Xcode, 34 %.*Connected, done.*It gets ready.*ioGrid looks at it, a day at most.*It earns/],
    ["getting ready when we have looked at it", {}, { cannot_build: `${FIRST}the image: Preparing to unpack .../124-default-jre_2%3a1.21-76_arm64.deb ...` },
      "Mac mini is getting ready.", /Now: It is setting itself up\s*Connected, done\s*ioGrid has looked at it, done\s*It gets ready\s*It earns/],
    ["getting ready for Android alone", { capabilities: { supportedWorkloadTypes: ["WORKLOAD_TYPE_IOS_BUILD"], androidBuildEnabled: true } },
      { cannot_build: `${FIRST}making the image for Android` }, "Mac mini is getting ready.", /That takes ten minutes or more\..*Now: It sets up Android/],
    ["getting Android ready beside the iPhone, before the machine of its image starts", {}, { cannot_build: "", cannot_fetch: "fetching the base with Debian (12%)" },
      "Mac mini is ready.", /It starts by itself\. Android is being made ready\./],
    ["getting Android ready beside the iPhone", {}, { cannot_build: "preparing: the image: Android from its open sources" }, "Mac mini sets up more.",
      /What it could do before is ready\. Nothing new comes to it until this is done, in ten minutes or more\..*Now: It loads Android/],
    ["trying again", {}, { cannot_build: "this Mac has no image yet: the packages of Debian failed: E: Unable to fetch some archives; the next try is at 09:12" },
      "Mac mini cannot work right now.", /Something went wrong while it got ready\. It tries again at 09:12, by its own clock\./],
    ["too old for new work", {}, { cannot_build: "preparing: it needs version 0.1.8 of ioGrid's program first" }, "Mac mini needs its new version.", /until it has version 0\.1\.8/],
    ["with too little room", {}, { cannot_build: "too little space: 49 GB free, 123 GB needed" }, "Mac mini has too little room.", /49 GB are free, and it needs 123/],
    ["with room for Android alone", {}, { cannot_build: "", cannot_fetch: "too little space: 49 GB free, 123 GB needed" }, "Mac mini is ready.", /The iPhone has no room yet\..*make 74 GB free/],
    ["with a fault of its own", {}, { cannot_build: "the disk is read-only" }, "Mac mini cannot work right now.", /It says: the disk is read-only\. It tries again by itself/],
    ["that waits for a new version", {}, { cannot_build: "this Mac has no image yet: it knows no kit; it waits for a new version of iogridd" }, "Mac mini cannot work right now.",
      /it waits for a new version of iogridd\.(?! It tries)/],
    ["whose owner has to bring something", {}, { cannot_build: "Apple's Rosetta is not on this Mac; `softwareupdate --install-rosetta` brings it" }, "Mac mini cannot work right now.",
      /brings it\. Type that in the Terminal of the Mac\. Then it goes on by itself\./],
    ["that needs its memory", {}, { cannot_build: "this Mac needs its memory for itself now; it goes on by itself when that is over" }, "Mac mini cannot work right now.",
      /when that is over\.(?! It tries)/],
    ["silent", { lastSeenAt: "2026-12-26T06:00:00Z" }, { cannot_build: "" }, "Mac mini is silent.", /No sign since.*What it earned is safe.*Wake it.*Look at its internet.*Sign in on it once/],
    ["stopped by us", { status: "PROVIDER_STATUS_SUSPENDED" }, { cannot_build: "" }, "Mac mini takes no work.", /ioGrid has stopped it\. Write to us/],
    ["of another kind", intel, undefined, "Mac mini is connected.", /need an Apple chip, and this Mac has none\. Its turn comes with the VPN/],
    ["small, and everything off", small, undefined, "Mac mini is switched off.",
      /This Mac has 8 GB: it runs Android phones\. Building apps and iPhones need 16\. They are off, so it earns nothing\. Only you can switch them on, at the Mac itself/],
    ["small, with a program that runs nothing there", older("0.1.8"), undefined, "Mac mini is switched off.",
      /it runs Android phones\..*First it needs version 0\.1\.9 of the program\. Then only you can switch the phones on/],
    ["small, and it gets ready", { ...small, capabilities: { androidBuildEnabled: true } }, { cannot_build: `${FIRST}making the image for Android` },
      "Mac mini is getting ready.", /That takes an hour or more\./],
    ["small, and nobody has looked at it", { ...small, capabilities: { androidBuildEnabled: true }, buildCheck: { checked: false } }, { cannot_build: "" },
      "Mac mini waits for our look.", /Ask us, the answer comes within a day\. Until then nothing runs on it\./],
    ["small, and it reports a little less", { ...older("0.1.9"), hostInfo: { ...older("0.1.9").hostInfo, totalMemoryMib: "8100" } }, undefined,
      "Mac mini is switched off.", /This Mac has 8 GB: it runs Android phones\./],
    ["small, and its phones are on", { ...small, capabilities: { androidBuildEnabled: true } }, { cannot_build: "" }, "Mac mini is ready.", /Nobody needs it right now/],
    ["with everything off", { capabilities: {} }, undefined, "Mac mini is switched off.", /Only you can switch that on, at the Mac itself/],
    ["changing over", {}, { cannot_build: "", renews: true }, "Mac mini is changing over.", /A build there goes to its end, and an open phone closes within some minutes\. Then it starts again/],
    ["taking a new version", {}, { cannot_build: UPDATES }, "Mac mini is changing over.", /Then it takes its new version/],
    ["taking a new version, with its phones closing", {}, { cannot_build: UPDATES, renews: true }, "Mac mini is changing over.", /Then it takes its new version/],
    ["taking over a new choice", {}, { cannot_build: CHANGES }, "Mac mini is changing over.", /with what you have chosen/],
    ["no Mac", linux, undefined, "Mac mini is connected.", /need a Mac with an Apple chip, and this computer is none.*This computer/],
  ])("%s", async (_, more, says, words, text) => {
    providers = [mac(more)];
    macs = says ? { [MAC]: { hears: true, ...says } } : {};
    await open();
    expect(headline()).toBe(words);
    expect(page()).toHaveTextContent(text);
    expect(document.body).not.toHaveTextContent(/arm64|Unable to fetch|the image/);
  });

  it("shows a share only where it is known, and else a bar that moves", async () => {
    const bar = () => screen.getByRole("progressbar", { name: "Mac mini gets ready, this step" });
    macs = { [MAC]: { cannot_build: `${FIRST}fetching the image for Xcode 26.6 (34%)`, hears: true } };
    await open();
    expect(bar()).toHaveAttribute("aria-valuenow", "34");
    macs = { [MAC]: { cannot_build: `${FIRST}the image: Unpacking libc6 (2%3a1.21) ...`, hears: true } };
    await passes(20_000);
    expect(bar()).not.toHaveAttribute("aria-valuenow");
    expect(bar()).toHaveClass("moves");
  });

  it("a Mac with 8 GB has one switch, for Android phones", async () => {
    const names = () => within(page()).getAllByRole("switch").map((s) => s.getAttribute("aria-label")).filter((name) => name !== "Share Mac mini");
    providers = [mac(small)];
    macs = {};
    await open();
    expect(names()).toEqual(["Android phones"]);
    expect(page()).toHaveTextContent(/Android phonesOff\. You can switch it on at the Mac itself\..*How to switch it on.*iogridd connect/);
    expect(page()).not.toHaveTextContent(/IOGRID_IOS_RUNNER|Not on this one|0\.1\.9 of/);

    // One version before: nothing says that it can be switched on today.
    providers = [mac(older("0.1.8"))];
    await open();
    expect(names()).toEqual(["Android phones"]);
    expect(page()).toHaveTextContent(/Android phonesOff\. It needs version 0\.1\.9 of the program first\./);
    expect(page()).toHaveTextContent(/First it needs version 0\.1\.9 of the program\. This page says when that is there for it\.\s*Then run this/);
    expect(page()).not.toHaveTextContent(/You can switch it on at the Mac itself|install\/mac/);

    // It was connected when nothing ran on it, and its program does not even know the switches.
    providers = [mac(older("0.1.6"))];
    await open();
    expect(page()).toHaveTextContent(/First it needs version 0\.1\.9 of the program\. Run this line in the Terminal of the Mac:curl -fsSL \S+\/install\/mac \| sh/);
    expect(page()).not.toHaveTextContent("IOGRID_IOS_RUNNER");

    // What can never run there can be switched off.
    providers = [mac({ ...small, capabilities: { iosBuildEnabled: true, androidBuildEnabled: true } })];
    macs = { [MAC]: { cannot_build: "", hears: true } };
    await open();
    expect(names()).toEqual(["Android phones", "iPhones and builds"]);
    expect(page()).toHaveTextContent("On. Uses 5 GB of the disk, and 4 GB of memory while a phone runs.");
    expect(page()).not.toHaveTextContent("How to switch it on");
  });

  describe("that was added for some work only", () => {
    const only = (...kinds: string[]) => ({ onlyKinds: { kinds: kinds.map((kind) => `WORKLOAD_TYPE_${kind}`) } });
    const BUILDS = "This Mac was added for iPhone builds and nothing else, so nobody opens a phone on it. No switch here or on the Mac changes that. To use it for more, write to us at support@iogrid.org.";
    /** Nothing here sends its owner to the Mac for what a switch there does not change. */
    const vain = () => {
      expect(page()).not.toHaveTextContent(/You can switch it on|How to switch it on|Only you can switch|until you switch it on yourself|iogridd connect/);
      expect(screen.getByTestId("line")).toHaveTextContent("Not on this one");
    };

    it("says so once, with what changes it", async () => {
      providers = [mac({ ...only("IOS_BUILD"), capabilities: { iosBuildEnabled: true } })];
      await open();
      expect(headline()).toBe("Mac mini is ready.");
      const may = screen.getByTestId("may");
      expect(may).toHaveTextContent(`What it may do${BUILDS}`);
      expect(within(may).getAllByRole("switch").map((s) => s.getAttribute("aria-label"))).toEqual(["iPhone builds"]);
      expect(may).toHaveTextContent("Android buildsNot on this one");
      vain();
      fireEvent.click(within(may).getByRole("switch"));
      const question = screen.getByRole("dialog", { name: "Switch off iPhone builds on Mac mini?" });
      expect(question).toHaveTextContent("It builds no more iPhone apps.An app that it builds is finished first.Then the Mac deletes");
    });

    it("still shows how to switch on what is left", async () => {
      providers = [mac({ ...only("IOS_BUILD"), capabilities: {} })];
      await open();
      expect(headline()).toBe("Mac mini is switched off.");
      expect(page()).toHaveTextContent("It builds no apps, so it earns nothing. Only you can switch that on, at the Mac itself.");
      expect(screen.getByTestId("may")).toHaveTextContent(/Android buildsNot on this one.*Off\. You can switch it on at the Mac itself\..*How to switch it on/);
    });

    it.each<[string, Partial<ProviderRef>, string]>([
      ["with nothing left that it could do", { ...small, ...only("IOS_BUILD") }, BUILDS],
      ["with room for phones alone", { ...small, ...only("ANDROID_BUILD") }, "This Mac was added for Android builds and nothing else, so nobody opens a phone on it."],
      ["with nothing at all", { ...only(), capabilities: {} }, "This Mac may do nothing for others. No switch here or on the Mac changes that. To use it for more, write to us at support@iogrid.org."],
      ["as an older server says it", { onlyKinds: {}, capabilities: {} }, "This Mac may do nothing for others."],
      ["for its internet and programs", { ...only("BANDWIDTH", "PROGRAM"), capabilities: {} }, "This Mac was added for sharing its internet and programs and nothing else, so nobody opens a phone on it."],
    ])("%s", async (_, more, words) => {
      providers = [mac(more)];
      await open();
      expect(headline()).toBe("Mac mini is connected.");
      expect(page()).toHaveTextContent(words);
      expect(page()).not.toHaveTextContent(/You can switch it on|How to switch it on|Only you can switch|iogridd connect/);
      expect(within(page()).queryByRole("switch")).toBeNull();
    });
  });

  it("one that can never do it hears one friendly sentence, and nothing that sounds as if it was for nothing", async () => {
    providers = [mac(intel)];
    macs = {};
    await open();
    expect(page()).not.toHaveTextContent(/pointless|useless|earns nothing|cannot earn|too small/);
    expect(screen.queryByRole("button", { name: /Ask/ })).toBeNull();
    expect(shared()).toBeNull();
    expect(page()).toHaveTextContent(/Phones and app builds.*Not on this one/);
    // What it can never do is no reason for a list, a pause or a switch.
    for (const title of ["What ran on it", "When it takes no work"]) expect(screen.queryByRole("heading", { name: title })).toBeNull();
    expect(page()).not.toHaveTextContent(/switch it off from anywhere/i);
  });
});

describe("a Windows PC", () => {
  it("has the one switch as an empty place, and says that nothing runs there yet", async () => {
    providers = [mac({ hostInfo: { platform: "PLATFORM_WINDOWS", architecture: "ARCHITECTURE_AMD64", totalMemoryMib: "32768", daemonVersion: "0.1.9" }, capabilities: {}, buildCheck: undefined })];
    macs = {};
    await open();
    expect(within(page()).queryByRole("switch")).toBeNull();
    expect(page()).toHaveTextContent("Share this computerioGrid brings no work to a Windows or Linux computer yet, so there is nothing to switch on here.");
    expect(page()).toHaveTextContent("Its turn comes with the programs of other people. That is not open yet.");
    expect(screen.getByTestId("line")).toHaveTextContent("Not open yet");
  });
});

describe("a pause", () => {
  it("shows at once, and goes back when the server says no", async () => {
    let say: (e?: unknown) => void = () => {};
    post.mockImplementationOnce(() => new Promise((_, fails) => (say = fails)));
    running = [order({ phone: false }), order({ build_id: "2", phone: true })];
    await open();
    await share(false);
    expect(post).toHaveBeenCalledWith(`${AT}/pause`, { on: true });
    expect(headline()).toBe("Mac mini is paused.");
    expect(page()).toHaveTextContent(
      /You paused it at \S+( PM)?\. A build that runs there goes to its end\. A phone that is open there closes within some minutes\. It takes no work until you say so\./,
    );
    await act(async () => say(new ApiError(503, "busy", "")));
    expect(headline()).toBe("Mac mini is earning.");
    expect(said()).toContain("That did not work, and nothing was changed. Try again in a moment.");
  });

  it("stands until the owner takes it back, on any device", async () => {
    await open();
    await share(false);
    expect(said()).toContain("Mac mini is paused.");
    programs = { [MAC]: program({ paused_at: new Date().toISOString() }) };
    macs = { [MAC]: { cannot_build: PAUSED_HERE, hears: true } };
    await open();
    expect(headline()).toBe("Mac mini is paused.");
    await share(true);
    expect(post).toHaveBeenLastCalledWith(`${AT}/pause`, { on: false });
    expect(said()).toContain("Mac mini goes on.");
    expect(headline()).not.toBe("Mac mini is paused.");
  });

  it("says what becomes of the connections that others have open there", async () => {
    providers = [mac({ capabilities: { supportedWorkloadTypes: ["WORKLOAD_TYPE_BANDWIDTH"] } })];
    await open();
    await share(false);
    expect(said()).toContain("Mac mini is paused. Internet connections that others still have open there go to their end.");
    expect(page()).toHaveTextContent(/You paused it at \S+( [AP]M)?\. It takes no work until you say so\. Internet connections that others still have open there go to their end\./);
  });

  // On only at the Mac, off from any device.
  it.each<[string, Record<string, object>, Record<string, object>]>([
    ["by the words of the program", { [MAC]: { cannot_build: "you have paused this machine", hears: true } }, {}],
    ["by its state, where it does not ask for work", {}, { [MAC]: { usage: {} } }],
  ])(
    "that was made at the Mac itself ends only there: %s",
    async (_, says, state) => {
      macs = says;
      states = state;
      await open();
      expect(headline()).toBe("Mac mini is paused.");
      expect(page()).toHaveTextContent("It was paused at the Mac itself. It goes on only there: “iogridd resume” in its Terminal.");
      expect(shared()).toBeNull();
    },
  );

  it("on both sides: here goes only the one that was made here, and the page says what is left", async () => {
    programs = { [MAC]: program({ paused_at: new Date().toISOString() }) };
    macs = { [MAC]: { cannot_build: "you have paused this machine", hears: true } };
    await open();
    expect(page()).toHaveTextContent(/You paused it at \S+( PM)?, and it was paused at the Mac itself too: that one ends only there, with “iogridd resume”/);
    await share(true);
    expect(headline()).toBe("Mac mini is paused.");
    expect(page()).toHaveTextContent("It was paused at the Mac itself. It goes on only there");
  });

  it("is not offered while ioGrid has stopped it, whatever its owner has pressed before", async () => {
    providers = [mac({ status: "PROVIDER_STATUS_SUSPENDED" })];
    programs = { [MAC]: program({ paused_at: new Date().toISOString() }) };
    await open();
    expect(headline()).toBe("Mac mini takes no work.");
    expect(shared()).toBeNull();
  });

  it("is not offered for one that an administrator has stopped, and the page says why", async () => {
    programs = { [MAC]: program({ paused_at: new Date().toISOString(), stopped_at: new Date().toISOString(), stopped_why: "It gives wrong answers" }) };
    await open();
    expect(headline()).toBe("Mac mini takes no work.");
    expect(page()).toHaveTextContent("ioGrid has stopped it: It gives wrong answers. It gets nothing new. A build that runs there is finished, and an open phone stays until its user closes it.");
    expect(shared()).toBeNull();
  });
});

/** What the program of this repository sends and says for a reason, read from its code. */
function ofProgram(reason: "ManuallyPaused" | "OperationsPause") {
  const read = (file: string) => fs.readFileSync(path.resolve(__dirname, "../../../daemon/crates", file), "utf8");
  const word = new RegExp(`PauseReason::${reason} => "(\\w+)"`).exec(read("scheduler/src/lib.rs"))![1]!;
  const value = new RegExp(`"paused_${word}" => S::(\\w+)`).exec(read("transport/src/convert.rs"))?.[1] ?? "Unspecified";
  const says = new RegExp(`PauseReason::${reason}\\) => (?:\\{\\s*)?Some\\("([^"]+)"`).exec(read("core/src/lib.rs"))![1]!;
  return { state: `SCHEDULER_STATE_${value.replace(/(?<=[a-z])(?=[A-Z])/g, "_").toUpperCase()}`, says };
}
const UNSPECIFIED = "SCHEDULER_STATE_UNSPECIFIED";

// The order in which it comes from a real Mac: the page, the heartbeat, the question for work.
describe.each([
  ["0.1.6 and 0.1.7", { here: UNSPECIFIED, there: UNSPECIFIED }],
  ["the program of this repository", { here: ofProgram("OperationsPause").state, there: ofProgram("ManuallyPaused").state }],
])("a pause as %s sends it", (_, sends) => {
  const AT_THE_MACHINE = /paused at the|iogridd resume/;
  // An answer leaves out a value of 0.
  const beats = (state: string) => (states = { [MAC]: { usage: {}, ...(state !== UNSPECIFIED && { state }) } });
  const asks = (cannot_build: string) => (macs = { [MAC]: { cannot_build, hears: true } });
  const pausedHere = (at?: string) => (programs = { [MAC]: program({ paused_at: at }) });
  const isPausedHere = () => {
    expect(headline()).toBe("Mac mini is paused.");
    expect(page()).toHaveTextContent(/You paused it at \S+( [AP]M)?\. It takes no work until you say so\./);
    expect(document.body).not.toHaveTextContent(AT_THE_MACHINE);
    expect(shared()).toBeEnabled();
    expect(shared()).not.toBeChecked();
  };
  const goesOn = () => {
    expect(headline()).toBe("Mac mini is connected.");
    expect(page()).toHaveTextContent("It goes on in a few seconds.");
    expect(document.body).not.toHaveTextContent(AT_THE_MACHINE);
    expect(shared()).toBeEnabled();
    expect(shared()).toBeChecked();
  };

  it.each([
    ["in the words of workloads-svc", PAUSED_HERE],
    ["in its own words", ofProgram("OperationsPause").says],
  ])("of the website is the website's from the press to the next work, %s", async (_, words) => {
    pausedHere();
    beats("SCHEDULER_STATE_ACTIVE");
    await open();
    post.mockImplementation(async (_, { on }) => pausedHere(on ? new Date().toISOString() : undefined));
    await share(false);
    isPausedHere();
    beats(sends.here);
    await passes(20_000);
    isPausedHere();
    asks(words);
    await passes(20_000);
    isPausedHere();
    await open(); // on another device
    isPausedHere();

    await share(true);
    goesOn();
    await passes(20_000);
    goesOn();
    await open();
    goesOn();
    beats("SCHEDULER_STATE_ACTIVE");
    asks("");
    await passes(20_000);
    expect(headline()).toBe("Mac mini is ready.");
  });

  it("is seen to be over soon after the press", async () => {
    pausedHere(new Date().toISOString());
    beats(sends.here);
    asks(PAUSED_HERE);
    await open();
    post.mockImplementation(async () => pausedHere());
    await share(true);
    beats("SCHEDULER_STATE_ACTIVE");
    asks("");
    await passes(8_000);
    expect(headline()).toBe("Mac mini is ready.");
  });

  it("keeps its button when the website did not end it", async () => {
    pausedHere(new Date().toISOString());
    beats(sends.here);
    asks(PAUSED_HERE);
    await open();
    post.mockRejectedValueOnce(new ApiError(503, "unavailable", ""));
    await share(true);
    isPausedHere();
  });

  it("at the Mac itself is said to be that, also below one of the website", async () => {
    pausedHere();
    beats(sends.there);
    asks(ofProgram("ManuallyPaused").says);
    await open();
    expect(page()).toHaveTextContent("It was paused at the Mac itself. It goes on only there");
    expect(shared()).toBeNull();
    // It was paused on the website too, and that one has ended.
    pausedHere(new Date().toISOString());
    beats(sends.here);
    asks(PAUSED_HERE);
    await open();
    post.mockImplementation(async () => pausedHere());
    await share(true);
    beats(sends.there);
    asks(ofProgram("ManuallyPaused").says);
    await passes(20_000);
    expect(headline()).toBe("Mac mini is paused.");
    expect(page()).toHaveTextContent("It was paused at the Mac itself. It goes on only there");
  });

  it("of a computer that never asks for work ends without a word of the other one", async () => {
    providers = [mac({ hostInfo: { platform: "PLATFORM_LINUX", daemonVersion: "0.1.7" }, capabilities: { supportedWorkloadTypes: ["WORKLOAD_TYPE_BANDWIDTH"] } })];
    macs = {};
    pausedHere(new Date().toISOString());
    beats(sends.here);
    await open();
    isPausedHere();
    post.mockImplementation(async () => pausedHere());
    await share(true);
    await passes(8_000);
    expect(headline()).not.toBe("Mac mini is paused.");
    expect(document.body).not.toHaveTextContent(AT_THE_MACHINE);
    beats("SCHEDULER_STATE_ACTIVE");
    await passes(40_000);
    expect(headline()).toBe("Mac mini is connected.");
    beats(sends.there);
    await passes(20_000);
    expect(page()).toHaveTextContent("It was paused at the computer itself.");
  });
});

describe("what it may do", () => {
  const box = () => screen.getByTestId("may");
  const does = (iphone: boolean, android: boolean) => ({ supportedWorkloadTypes: ["WORKLOAD_TYPE_IOS_BUILD"], iosBuildEnabled: iphone, androidBuildEnabled: android });

  it("goes off here after one question, and on again only at the Mac", async () => {
    await open();
    for (const name of ["Android phones and builds", "iPhones and builds"]) expect(within(box()).getByRole("switch", { name })).toBeChecked();
    fireEvent.click(screen.getByRole("switch", { name: "iPhones and builds" }));
    expect(post).not.toHaveBeenCalled();
    const question = screen.getByRole("dialog", { name: "Switch off iPhones and builds on Mac mini?" });
    for (const words of ["builds no more iPhone apps", "An app that it builds is finished first. An open phone is saved", "up to 85 GB", "again only at the Mac itself"]) {
      expect(question).toHaveTextContent(words);
    }
    fireEvent.click(button("Switch it off")); // he has pressed twice, and has not read it
    await passes();
    expect(post).not.toHaveBeenCalled();
    await press("Switch it off");
    expect(post).toHaveBeenCalledWith(`${AT}/switch-off`, { platforms: ["ios"] });
    expect(screen.getByRole("switch", { name: "iPhones and builds" })).toBeDisabled();
    expect(box()).toHaveTextContent("Goes off when the last one on it has ended.");
    expect(screen.getByRole("switch", { name: "Android phones and builds" })).toBeChecked();
    expect(screen.getByRole("heading", { name: "What it may do" })).toHaveFocus();

    providers = [mac({ capabilities: does(false, true) })];
    await passes(20_000);
    expect(screen.getByRole("switch", { name: "iPhones and builds" })).toBeDisabled();
    expect(box()).toHaveTextContent("Off. You can switch it on at the Mac itself.");
    expect(box()).toHaveTextContent(/“Choose what this Mac does for others”.*iogridd connect/);
    // It was switched on again at the Mac.
    providers = [mac()];
    await passes(20_000);
    expect(screen.getByRole("switch", { name: "iPhones and builds" })).toBeEnabled();
  });

  it("stays on when he keeps it, and when it did not work", async () => {
    post.mockRejectedValueOnce(new ApiError(503, "busy", ""));
    await open();
    fireEvent.click(screen.getByRole("switch", { name: "iPhones and builds" }));
    await press("Switch it off");
    expect(within(screen.getByRole("dialog")).getByRole("alert")).toHaveTextContent("nothing was changed");
    await press("Keep it on");
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(screen.getByRole("switch", { name: "iPhones and builds" })).toBeChecked();
  });

  it("has no switch for a program that hears no such word, and says how to switch it on there", async () => {
    macs = { [MAC]: { cannot_build: "" } };
    providers = [mac({ hostInfo: { ...mac().hostInfo, daemonVersion: "0.1.6" }, capabilities: does(true, false) })];
    await open();
    expect(screen.queryByRole("switch", { name: "iPhones and builds" })).toBeNull();
    expect(box()).toHaveTextContent(/iPhones and builds.*On\./);
    expect(box()).not.toHaveTextContent(/off from anywhere/);
    expect(box()).toHaveTextContent(`curl -fsSL ${window.location.origin}/install/mac | IOGRID_IOS_RUNNER=tart sh`);
  });

  it("has a line for the owner's own iPhone, once that is open", async () => {
    await open();
    expect(box()).not.toHaveTextContent("Your own iPhone");
    vpn = { on: true, computers: [{ id: MAC, there: true, yes: true, offered: true }], devices: [] };
    await open();
    expect(box()).toHaveTextContent("Your own iPhone, through this internetOn. No device uses it yet. It brings nothing and costs nothing.");
    expect(within(box()).getByRole("link", { name: "My devices" })).toHaveAttribute("href", "/use/vpn");
  });

  it.each<[MachineProgram["uplink"], RegExp | null]>([
    [{ kind: "home", address: "changing" }, /By the address that this Mac reaches us from, its internet counts as one in a home, and that address changes\./],
    [{ kind: "datacenter", address: "fixed" }, /its internet counts as one in a data center, and that address stays the same\./],
    [{ kind: "home", address: "unknown" }, /its internet counts as one in a home\./],
    [{ kind: "unknown", address: "fixed" }, /does not tell whether it is in a home or in a data center\./],
    [undefined, null],
  ])("says what its internet connection counts as: %o", async (uplink, words) => {
    programs = { [MAC]: program({ uplink }) };
    await open();
    if (words) expect(screen.getByTestId("line")).toHaveTextContent(words);
    else expect(page()).not.toHaveTextContent(/data center|reaches us from/);
  });

  it("names the internet connection, which only the Mac itself changes", async () => {
    await open();
    const line = () => screen.getByTestId("line");
    expect(line()).toHaveTextContent(/Not open yetIt stays off until you switch it on yourself\. The large switch does not change it\./);
    expect(line()).toHaveTextContent("Whether you may share your line depends on your country and your contract. You decide.");
    states[MAC] = { state: "SCHEDULER_STATE_ACTIVE", usage: {} };
    providers = [mac({ capabilities: { ...does(true, true), supportedWorkloadTypes: ["WORKLOAD_TYPE_BANDWIDTH"] } })];
    await open();
    expect(line()).toHaveTextContent("On, and it brings nothing yet. To stop that, run on it: sudo iogridd configure --share-connection no");
  });
});

describe("a home that people at our VPN go out through", () => {
  const line = () => screen.getByTestId("line");
  const sharing = (more: object = {}, month: object = {}) => ({
    on: true,
    computers: [{ id: MAC, offered: true, state: "on", takes: 5, guests: 0, ...more }],
    month: { minutes: 150, needs_minutes: 1440, days: 7, enough: false, ...month },
  });
  const its = () => within(line()).getByRole("switch", { name: "Share my internet, Mac mini" });

  it.each<[object, RegExp]>([
    [{}, /On\. Nobody uses it just now\..*Your home was there for 2 of 24 hours within 7 days\./],
    [{ guests: 1 }, /One person at our VPN uses it now\./],
    [{ guests: 3 }, /3 people at our VPN use it now\./],
    [{ state: "waits", waits: "datacenter" }, /nobody comes: the address of its internet counts as one of a data center/],
    [{ state: "waits", waits: "battery" }, /It waits until it is on its charger\./],
    [{ state: "waits", waits: "elsewhere" }, /not in the network in which you said yes/],
    [{ state: "waits", waits: "month" }, /what you allow in one is used up/],
    [{ state: "waits", waits: "lists" }, /It waits: our lists of dangerous sites are not there yet or too old\./],
    [{ state: "waits", waits: "paused" }, /because this computer is paused/],
    [{ state: "waits", waits: "program" }, /nobody comes yet: the ioGrid program there is too old for it/],
    [{ state: "waits", waits: "new word" }, /It is on, and waits for a moment\./],
  ])("says what goes on there: %o", async (more, words) => {
    shares = sharing(more);
    await open();
    expect(line()).toHaveTextContent(words);
    expect(its()).toBeChecked();
    expect(line()).toHaveTextContent("Whether you may share your line depends on your country and your contract. You decide.");
  });

  it("says when a month of the VPN costs nothing", async () => {
    shares = sharing({}, { enough: true });
    await open();
    expect(line()).toHaveTextContent("A month of the VPN costs you nothing now, once in 30 days.");
    expect(within(line()).getByRole("link", { name: "Take your month" })).toHaveAttribute("href", "/balance/vpn");
  });

  it("is ended from anywhere, after one question", async () => {
    shares = sharing({ guests: 2 });
    await open();
    await settles(its());
    fireEvent.click(its());
    await passes();
    expect(del).not.toHaveBeenCalled();
    expect(screen.getByRole("dialog")).toHaveTextContent("It ends at once, for everybody who goes out through your home now.");
    shares = sharing({ state: "off", takes: 0 });
    await press("Stop it");
    expect(del).toHaveBeenCalledWith(`/api/v1/vpn/shares/${MAC}`);
    expect(said()).toContain("Nobody goes out through Mac mini any more.");
    expect(within(line()).queryByRole("switch")).toBeNull();
    expect(line()).toHaveTextContent(/Off.*Switching it on works only at the computer itself.*“Choose what this Mac does for others”/);
  });

  it("is kept off for a computer that is silent", async () => {
    providers = [mac({ status: "PROVIDER_STATUS_OFFLINE", lastSeenAt: ago(600) })];
    shares = sharing({ state: "off", takes: 0 });
    await open();
    expect(line()).toHaveTextContent("It is silent, so nobody goes out through it now.");
    await press("Keep it off when it comes back");
    await press("Stop it");
    expect(del).toHaveBeenCalledWith(`/api/v1/vpn/shares/${MAC}`);
  });

  it.each([
    ["PLATFORM_WINDOWS", "Windows 11", '& "$env:ProgramFiles\\iogrid\\iogridd.exe" configure --share-my-internet yes'],
    ["PLATFORM_LINUX", "Debian 13", "iogridd configure --share-my-internet yes"],
  ])("is switched on with one line at %s", async (platform, osVersion, command) => {
    providers = [mac({ hostInfo: { platform, osVersion }, capabilities: {}, buildCheck: undefined })];
    macs = {};
    shares = sharing({ state: "off", takes: 0 });
    await open();
    expect(line()).toHaveTextContent(command);
  });

  it("is not offered where the law does not allow it", async () => {
    shares = sharing({ state: "off", takes: 0, offered: false });
    await open();
    expect(line()).toHaveTextContent(/Not where it is.*The law there forbids it or asks for a permit/);
    expect(line()).not.toHaveTextContent("Switching it on");
  });
});

describe("the new terms for owners", () => {
  const card = () => screen.queryByTestId("new-terms");
  const NOW = ownerTermsVersion(true, true);
  const AT_TERMS = "/api/v1/provide/terms";

  it("are asked about once, and a yes switches nothing on", async () => {
    terms = { accepted: "2026-12-26", answered: "2026-12-26" };
    await open();
    const switches = within(page()).getAllByRole("switch").length;
    expect(card()).toHaveTextContent(/ioGrid’s own AI, which writes down what people say and reads texts aloud, and later for programs of other people/);
    expect(card()).toHaveTextContent("Your answer here switches nothing on.");
    expect(within(card()!).queryByRole("switch")).toBeNull();
    expect(within(card()!).getByRole("link", { name: "terms for owners" })).toHaveAttribute("href", "/terms#owners");
    for (const word of [/provider/i, /customer/i, /machine/i, /tokens/i]) expect(page()).not.toHaveTextContent(word);
    await press("I agree");
    expect(post.mock.calls).toEqual([[AT_TERMS, { version: NOW, yes: true }]]);
    expect(said()).toContain("Thank you. That counts for all of your computers.");
    expect(card()).toBeNull();
    terms = { accepted: NOW, answered: NOW };
    await open();
    expect(card()).toBeNull();
    expect(screen.queryByRole("button", { name: "Agree to the new terms" })).toBeNull();
    expect(within(page()).getAllByRole("switch")).toHaveLength(switches);
  });

  it("change nothing with a no, which can be taken back later", async () => {
    terms = { accepted: "", answered: "" };
    await open();
    await press("No, leave it as it is");
    expect(post.mock.calls).toEqual([[AT_TERMS, { version: NOW, yes: false }]]);
    expect(card()).toBeNull();
    terms = { accepted: "", answered: NOW };
    await open();
    expect(card()).toBeNull();
    expect(page()).toHaveTextContent("You have not agreed to the new ones, so no AI of ioGrid and no programs of other people come to your computers.");
    terms = { accepted: NOW, answered: NOW };
    await press("Agree to the new terms");
    expect(post).toHaveBeenLastCalledWith(AT_TERMS, { version: NOW, yes: true });
    await passes();
    expect(page()).not.toHaveTextContent("You have not agreed to the new ones");
  });

  it.each([[true], [false]])("ask nobody again who answered the ones that named AI and programs, with homes: %s", async (homes) => {
    terms = { accepted: TERMS_FOR_PROGRAMS, answered: TERMS_FOR_PROGRAMS };
    await open({ homes });
    expect(card()).toBeNull();
    expect(screen.queryByRole("button", { name: "Agree to the new terms" })).toBeNull();
  });

  it("stay there when the answer could not be kept", async () => {
    post.mockRejectedValueOnce(new ApiError(503, "busy", ""));
    terms = { accepted: "", answered: "" };
    await open();
    await press("I agree");
    expect(within(card()!).getByRole("alert")).toHaveTextContent("Try again in a moment");
    await press("I agree");
    expect(card()).toBeNull();
  });

  it("stand above the list of several computers", async () => {
    providers = [mac(), mac({ id: { value: OTHER }, displayName: "MacBook" })];
    terms = { accepted: "", answered: "" };
    await open();
    expect(card()).toBeInTheDocument();
  });

  it.each<[string, () => void, boolean]>([
    ["the website has the older text", () => {}, false],
    ["nobody knows what was answered before", () => (terms = undefined), true],
    ["it is no Mac with an Apple chip", () => (providers = [mac(intel)]), true],
    ["our look can be asked for, and that accepts them too", () => (providers = [mac({ buildCheck: {} })]), true],
  ])("are not asked about when %s", async (_, is, switches) => {
    terms = { accepted: "", answered: "" };
    is();
    await open({ switches });
    expect(headline()).toMatch(/Mac mini/);
    expect(card()).toBeNull();
  });

  it("can be agreed to at another computer than a Mac", async () => {
    providers = [mac({ hostInfo: { platform: "PLATFORM_LINUX" }, capabilities: {}, buildCheck: undefined })];
    macs = {};
    terms = { accepted: "", answered: "" };
    await open();
    expect(card()).toBeNull();
    await press("Agree to the new terms");
    expect(post).toHaveBeenLastCalledWith(AT_TERMS, { version: NOW, yes: true });
  });
});

describe("a computer that may be one he has already", () => {
  const card = () => screen.queryByTestId("same-computer");
  const two = () => {
    providers = [mac({ displayName: "Mac mini (2)", registeredAt: ago(10) }), mac({ id: { value: OTHER }, lastSeenAt: ago(3 * 24 * 60) })];
    programs = { [MAC]: program({ same_as: { id: OTHER, name: "Mac mini", seen_at: ago(3 * 24 * 60) } }), [OTHER]: program() };
  };
  const one = () => {
    providers = [mac()];
    programs = { [MAC]: program() };
  };

  it("is asked about in the list and on its page, with the last sign of the old one", async () => {
    two();
    for (const id of [undefined, MAC]) {
      await open({ id });
      expect(card()).toHaveTextContent(/You added Mac mini \(2\) at \S+( PM)?\. Mac mini is silent: its last sign came on 23 December, \S+( PM)?\./);
      expect(card()).toHaveTextContent("What the old one earned stays yours.");
      for (const word of [/provider/i, /machine/i, /hardware/i, /\bentry\b/i]) expect(card()).not.toHaveTextContent(word);
    }
    await open({ id: OTHER });
    expect(card()).toBeNull();
  });

  it("becomes one with a yes, which takes the old one out", async () => {
    two();
    await open({ id: MAC });
    del.mockImplementationOnce(async () => one());
    await press("Yes, it is the same");
    expect(del.mock.calls).toEqual([[`/api/v1/provide/machines/${OTHER}?same_as=${MAC}`]]);
    expect(post).not.toHaveBeenCalled();
    expect(said()).toContain("They are one computer now: Mac mini. What it earned stays yours.");
    expect(card()).toBeNull();
    await passes();
    expect(headline()).toMatch(/^Mac mini is/);
  });

  it("keeps its own name when the old one had another", async () => {
    two();
    providers[0] = mac({ displayName: "Garage", registeredAt: ago(10) });
    await open({ id: MAC });
    expect(card()).toHaveTextContent("With a yes only the new one stays, and it is called Garage.");
    await press("Yes, it is the same");
    expect(said()).toContain("They are one computer now: Garage. What it earned stays yours.");
  });

  it("is told when the program from before still speaks, and what to do", async () => {
    const second = () => screen.queryByTestId("second-computer");
    one();
    await open();
    expect(second()).toBeNull();
    programs = { [MAC]: program({ old_key_seen_at: ago(3 * 24 * 60) }) };
    for (const id of [undefined, MAC]) {
      await open({ id });
      expect(second()).toHaveTextContent(/Mac mini was set up again, and the program that it had before still speaks to us: the last time on 23 December, \S+( PM)?\./);
      expect(second()).toHaveTextContent("If that is a second computer, set that one up with a new command. Then both stand here.");
      expect(within(second()!).getByRole("link", { name: "Get a new command" })).toHaveAttribute("href", "/macs/new");
      for (const word of [/provider/i, /machine/i, /\bkey\b/i, /\bentry\b/i]) expect(second()).not.toHaveTextContent(word);
    }
    expect(card()).toBeNull();
  });

  it("stays two with a no, and nothing is taken out", async () => {
    two();
    await open();
    await press("No, it is another one");
    expect(post.mock.calls).toEqual([[`${AT}/other-computer`, {}]]);
    expect(del).not.toHaveBeenCalled();
    expect(said()).toContain("Mac mini (2) and Mac mini stay two computers.");
    expect(card()).toBeNull();
  });

  it.each([
    [new ApiError(409, "still_at_work", ""), "The old one has given a sign in the meantime, so they are two computers. Nothing was changed."],
    [new ApiError(503, "busy", ""), "That did not work, and nothing was changed. Try again in a moment."],
  ])("says so when the yes could not be kept: %s", async (refused, words) => {
    two();
    await open();
    del.mockRejectedValueOnce(refused);
    await press("Yes, it is the same");
    expect(within(card()!).getByRole("alert")).toHaveTextContent(words);
    expect(button("Yes, it is the same")).toBeEnabled();
  });

  it("is not asked about when nobody asks, whatever the names are", async () => {
    two();
    programs = { [MAC]: program(), [OTHER]: program() };
    await open();
    expect(card()).toBeNull();
    programs = undefined;
    await open();
    expect(card()).toBeNull();
  });
});

describe("our look at it", () => {
  const box = () => screen.queryByTestId("ask-us");

  it.each([[true, true], [true, false], [false, false]])("is asked for with the terms that he reads there: %s, %s", async (switches, homes) => {
    providers = [mac({ buildCheck: {} })];
    await open({ switches, homes });
    expect(headline()).toBe("Mac mini waits for our look.");
    expect(box()).toHaveTextContent("you do not look into the apps and data of the people who use it, and you keep none of them");
    expect(within(box()!).getByRole("link", { name: "terms for owners" })).toHaveAttribute("href", "/terms#owners");
    await press(/^Ask us to look/);
    expect(post).toHaveBeenCalledWith(`${AT}/build-check`, { terms: ownerTermsVersion(switches, homes) });
  });

  it("can be asked for while it still gets ready", async () => {
    providers = [mac({ buildCheck: {} })];
    macs = { [MAC]: { cannot_build: `${FIRST}it begins to get one`, hears: true } };
    await open();
    expect(headline()).toBe("Mac mini is getting ready.");
    expect(button(/^Ask us to look/)).toBeEnabled();
  });

  it("says that the question waits, since when, and for how long", async () => {
    providers = [mac({ buildCheck: { askedAt: ago(60) } })];
    await open();
    expect(headline()).toBe("We look at Mac mini.");
    expect(page()).toHaveTextContent(/You asked at \S+( PM)?, and the answer comes here within a day\./);
    expect(box()).toBeNull();
  });

  it("says why it has to be done once more after the computer was set up again", async () => {
    providers = [mac({ buildCheck: { answeredAt: ago(1), reason: "it was set up again, so ioGrid has to look at it once more" } })];
    await open();
    expect(headline()).toBe("Mac mini waits for our look.");
    expect(page()).toHaveTextContent("It was set up again, so we have to look at it once more. Ask us, the answer comes within a day.");
    expect(page()).not.toHaveTextContent(/said no/);
    await press(/^Ask us to look/);
    expect(post).toHaveBeenCalledWith(`${AT}/build-check`, expect.anything());
  });

  it("gives the reason of a no, and he may ask again", async () => {
    providers = [mac({ buildCheck: { askedAt: ago(600), answeredAt: ago(60), reason: "The disk is full." } })];
    await open();
    expect(page()).toHaveTextContent("We looked at it and said no: The disk is full.");
    await press(/^Ask us to look again/);
    expect(post).toHaveBeenCalledTimes(1);
  });

  it("says why asking did not work, and lets him try again", async () => {
    post.mockRejectedValueOnce(new ApiError(503, "busy", ""));
    providers = [mac({ buildCheck: {} })];
    await open();
    await press(/^Ask us to look/);
    expect(within(box()!).getByRole("alert")).toHaveTextContent("Try again in a moment");
    expect(button(/^Ask us to look/)).toBeEnabled();
  });

  it.each<[string, Partial<ProviderRef>]>([
    ["one that is looked at", {}],
    ["one with everything off", { buildCheck: {}, capabilities: {} }],
    ["one that ioGrid has stopped", { buildCheck: {}, status: "PROVIDER_STATUS_SUSPENDED" }],
    ["a server that does not know it yet", { buildCheck: undefined }],
  ])("is no question for %s", async (_, more) => {
    providers = [mac(more)];
    await open();
    expect(box()).toBeNull();
  });
});

describe("a new version", () => {
  const box = () => screen.queryByTestId("new-version");
  const has = async (more: Partial<MachineProgram> = {}, says: object = { cannot_build: "", hears: true }) => {
    programs = { [MAC]: program(more) };
    macs = { [MAC]: says };
    await open();
  };

  it("is no word when it has the newest one", async () => {
    await has();
    expect(box()).toBeNull();
    expect(page()).toHaveTextContent("version 0.1.7, the newest");
  });

  it("comes with one button, when nobody uses the Mac", async () => {
    await has({ state: "offered", wanted });
    expect(box()).toHaveTextContent("Version 0.1.8 is there.Phones start faster. It takes over when nobody uses the Mac: a build goes to its end, an open phone closes for it. Nothing is switched on by it.");
    await press("Update Mac mini");
    expect(post).toHaveBeenCalledWith(`${AT}/program`, { version: "0.1.8" });
    expect(said()).toContain("Mac mini gets it, and takes it over when nobody uses it.");
  });

  it("comes to a Linux computer in the same way", async () => {
    providers = [mac({ displayName: "Office", hostInfo: { platform: "PLATFORM_LINUX", daemonVersion: "0.1.7" }, capabilities: {} })];
    await has({ platform: "linux", state: "offered", wanted });
    expect(box()).toHaveTextContent("It takes over when nobody uses the computer:");
    await press("Update Office");
    expect(post).toHaveBeenCalledWith(`${AT}/program`, { version: "0.1.8" });
    expect(screen.getByRole("switch", { name: "New versions of Office by themselves" })).toBeEnabled();
  });

  it("reaches one that is paused", async () => {
    await has({ state: "offered", wanted, paused_at: new Date().toISOString() }, { cannot_build: PAUSED_HERE, hears: true });
    expect(headline()).toBe("Mac mini is paused.");
    expect(button("Update Mac mini")).toBeEnabled();
  });

  it("says why the button did not work", async () => {
    post.mockRejectedValueOnce(new ApiError(503, "busy", ""));
    await has({ state: "offered", wanted });
    await press("Update Mac mini");
    expect(within(box()!).getByRole("alert")).toHaveTextContent("nothing was changed");
  });

  it.each([true, false])("comes by itself each time when its owner wants that: %s", async (always) => {
    await has({ always });
    const choice = screen.getByRole("switch", { name: "New versions of Mac mini by themselves" });
    expect(choice).toHaveAttribute("aria-checked", String(always));
    fireEvent.click(choice);
    await passes();
    expect(post).toHaveBeenCalledWith(`${AT}/program`, { always: !always });
  });

  it.each<[Partial<MachineProgram>, string]>([
    [{ state: "offered" }, "Version 0.1.8 comes now."],
    [{ state: "fetching" }, "Version 0.1.8 is on its way to it."],
    [{ state: "fetching", why: "not enough room on the disk" }, "Version 0.1.8 is not on it yet.Phones start faster. Not enough room on the disk. It tries again by itself."],
    [{ state: "waiting", customers: 2 }, "Version 0.1.8 is on it.Phones start faster. It takes over when nobody uses it. Now 2 do."],
    [{ state: "waiting", customers: 2, wanted: { ...wanted, go: true, now: true } }, "Version 0.1.8 takes over now."],
    [{ state: "installing" }, "Version 0.1.8 takes over now."],
    [{ state: "failed", why: "it does not start" }, "Version 0.1.8 does not run on it.Phones start faster. It does not start. The one before goes on, and we have a look."],
  ])("tells how far it is: %o", async (more, words) => {
    await has({ wanted: { ...wanted, go: true }, ...more });
    expect(box()).toHaveTextContent(words);
    expect(screen.queryByRole("button", { name: "Update Mac mini" })).toBeNull();
  });

  it("needs the line where the program cannot do it alone", async () => {
    await has({ state: "offered", wanted, can: false });
    expect(box()).toHaveTextContent(`run this line once in its Terminal:curl -fsSL ${window.location.origin}/install/mac | sh`);
    expect(screen.queryByRole("button", { name: "Update Mac mini" })).toBeNull();
    expect(screen.queryByRole("switch", { name: /New versions/ })).toBeNull();
  });

  it("says from when on a Mac has to have it, and what is after that", async () => {
    await has({ state: "waiting", customers: 1, wanted: { ...wanted, go: true, by: "2030-01-02T10:30:00Z" } });
    expect(box()).toHaveTextContent(/From .*2.* on it takes no work without it\./);
    await has({ state: "failed", why: "x", refused: true, wanted: { ...wanted, go: true, by: "2026-12-20T10:30:00Z" } });
    expect(headline()).toBe("Mac mini needs its new version.");
    expect(page()).toHaveTextContent("It takes no work until it has version 0.1.8.");
    expect(box()).not.toHaveTextContent(/From .* on it takes/);
  });

  it("is not shown for one that is silent", async () => {
    providers = [mac({ lastSeenAt: "2026-12-01T10:00:00Z" })];
    await has({ state: "offered", wanted });
    expect(box()).toBeNull();
  });

  const OLDER = "A new version of ioGrid is there for it.";
  it.each([["0.1.6", true, true], ["0.0.9", true, true], ["0.1.6", false, false], ["0.1.7", true, false], ["0.1.10", true, false], ["1.0.0", true, false]])(
    "program %s, with the setting %s: he reads what to do once: %s",
    async (daemonVersion, switches, told) => {
      providers = [mac({ hostInfo: { ...mac().hostInfo, daemonVersion } })];
      programs = { [MAC]: program({ version: daemonVersion, state: "old", can: false }) };
      await open({ switches });
      if (told) expect(page()).toHaveTextContent(`${OLDER}It brings a switch for each thing that it may do. The one that it has now passes on the internet traffic of others as long as it runs.`);
      else expect(page()).not.toHaveTextContent(OLDER);
    },
  );
});

describe("taking it out", () => {
  it("asks once, says what ends and what stays, and leads home", async () => {
    del.mockImplementation(async () => void (providers = []));
    await open();
    await press("Take it out Mac mini");
    expect(del).not.toHaveBeenCalled();
    const question = screen.getByRole("dialog", { name: "Take Mac mini out of ioGrid?" });
    for (const words of ["A phone or an app that runs on it ends at once.", "What it has earned stays yours.", "iogridd uninstall", "ioGrid then looks at it anew"]) expect(question).toHaveTextContent(words);
    const yes = within(question).getByRole("button", { name: "Take it out" });
    fireEvent.click(yes); // he has pressed twice, and has not read it
    await passes();
    expect(del).not.toHaveBeenCalled();
    await settles(yes);
    fireEvent.click(yes);
    await passes();
    expect(del).toHaveBeenCalledWith(AT);
    await passes(1_000);
    expect(new Set(replace.mock.calls.flat()), "and nowhere else, also when the list is empty").toEqual(new Set(["/home"]));
    expect(said()).toContain("Mac mini is out of ioGrid. What it earned stays yours.");
  });

  it("does nothing when he keeps it, and says when it did not work", async () => {
    del.mockRejectedValueOnce(new ApiError(503, "busy", ""));
    await open();
    await press("Take it out Mac mini");
    const yes = within(screen.getByRole("dialog")).getByRole("button", { name: "Take it out" });
    await settles(yes);
    fireEvent.click(yes);
    await passes();
    expect(within(screen.getByRole("dialog")).getByRole("alert")).toHaveTextContent("nothing was changed");
    await press("Keep it");
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(replace).not.toHaveBeenCalled();
  });
});

describe("several Macs", () => {
  const studio = (more: Partial<ProviderRef> = {}) => mac({ id: { value: OTHER }, displayName: "Studio", ...more });
  beforeEach(() => {
    providers = [mac(), studio()];
    macs = { [MAC]: { cannot_build: "", hears: true }, [OTHER]: { cannot_build: "", hears: true } };
  });

  it("stand in a list, the silent ones first, each with its page", async () => {
    providers = [mac(), studio({ lastSeenAt: ago(60) })];
    running = [order()];
    builds = [ran()];
    await open();
    expect(headline()).toBe("One of two computers earns.");
    expect(page()).toHaveTextContent("+5.95 so far with what runs on them now.");
    const rows = within(screen.getByRole("list", { name: "Two of them" })).getAllByRole("listitem");
    expect(within(rows[0]!).getByRole("link", { name: "Studio is silent." })).toHaveAttribute("href", `/macs/${OTHER}`);
    expect(within(rows[0]!).queryByRole("button")).toBeNull();
    expect(within(rows[1]!).getByRole("link", { name: "Mac mini is earning." })).toHaveAttribute("href", `/macs/${MAC}`);
    expect(rows[1]).toHaveTextContent("14.62in December");
  });

  it("are paused together, and one that says no goes on", async () => {
    post.mockImplementation(async (path: string) => {
      if (path.includes(OTHER)) throw new ApiError(503, "busy", "");
      return {};
    });
    await open();
    await press("Pause them all");
    expect(post.mock.calls.map(([path]) => path)).toEqual([`${AT}/pause`, `/api/v1/provide/machines/${OTHER}/pause`]);
    expect(page()).toHaveTextContent("Mac mini is paused.");
    expect(page()).toHaveTextContent("Studio is ready.");
    expect(said()).toContain("That did not work, and nothing was changed. Try again in a moment.");
  });

  it("each has its page, and one that is gone says so", async () => {
    await open({ id: OTHER });
    expect(headline()).toBe("Studio is ready.");
    expect(screen.getByRole("link", { name: "All of them" })).toHaveAttribute("href", "/macs");
    await open({ id: "55555555-5555-4555-8555-555555555555" });
    expect(headline()).toBe("This computer is not in your account.");
  });
});

it("without a Mac it leads to the way to connect one", async () => {
  providers = [];
  await open();
  expect(replace).toHaveBeenCalledWith("/macs/new");
});

it("shows them also while his workspaces do not answer: they are the person's", async () => {
  workspace = { ...HIS, id: null, error: "HTTP 503", all: [] };
  await open();
  expect(headline()).toBe("Mac mini is ready.");
  expect(get.mock.calls.map(([path]) => path).filter((path) => path.startsWith("/api/v1/customer"))).toEqual([]);
});

it("without an answer it says so, and no number", async () => {
  get.mockRejectedValue(new ApiError(503, "unavailable", ""));
  await open();
  expect(headline()).toBe("Your computers do not answer right now.");
  expect(page()).not.toHaveTextContent(/\d/);
});

describe("the name of a Mac", () => {
  const of = (displayName: string, hostInfo = mac().hostInfo) => machineName({ ...mac(), displayName, hostInfo });

  it.each([
    ["Studio Mac", "Studio Mac"],
    ["Studio-Mac.local", "Studio-Mac"],
    ["Studio-Mac.local (2)", "Studio-Mac (2)"],
    ["Mac no. 5", "Mac no. 5"],
  ])("stays as its owner gave it: %s", (reported, name) => {
    expect(of(reported)).toEqual({ name });
  });

  it.each(["ip-10-0-0-7.example.internal", "ip-10-0-0-7", "host7.example.net (2)"])("is made for one of the network, which stays in the small print: %s", (technical) => {
    expect(of(technical)).toEqual({ name: "Mac with M4", technical });
    expect(of(technical, { platform: "PLATFORM_LINUX", cpuModel: "Some CPU" }).name).toBe("Linux computer");
    expect(of(technical, null).name).toBe("Your machine");
  });
});
