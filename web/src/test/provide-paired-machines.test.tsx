/**
 * The card of the owner's machines (#318): a name he knows, whether it takes orders, and
 * what it lends. The fixture has the shape gateway-bff emits: protojson.
 */
import { afterEach, describe, expect, it } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { PairedMachinesCard } from "@/components/dashboard/paired-machines-card";
import { machineName } from "@/lib/machine";
import type { GetCurrentStateResponse, ProviderRef } from "@/lib/types";

const NOW = Date.parse("2026-12-20T12:00:00Z");
const ID = "11111111-0000-4000-8000-0000000094d8";

const mac: ProviderRef = {
  id: { value: ID },
  displayName: "Studio-Mac",
  status: "PROVIDER_STATUS_ACTIVE",
  hostInfo: {
    platform: "PLATFORM_MACOS",
    architecture: "ARCHITECTURE_ARM64",
    osVersion: "macOS 26.5.1 Tahoe",
    daemonVersion: "0.1.6",
    totalMemoryMib: "24576",
    cpuModel: "Apple M4",
    cpuLogicalCores: 10,
  },
  capabilities: {
    supportedWorkloadTypes: ["WORKLOAD_TYPE_BANDWIDTH", "WORKLOAD_TYPE_IOS_BUILD"],
    iosBuildEnabled: true,
  },
  registeredAt: "2026-12-19T10:00:00Z",
  lastSeenAt: "2026-12-20T11:59:57Z",
};

/** protojson leaves out a zero, so a pause of the owner has no `state` at all. */
const report = (state?: string, bytes = "0") =>
  ({
    ...(state ? { state: `SCHEDULER_STATE_${state}` } : {}),
    usage: { bandwidthUsedBytesThisMonth: bytes, cpuPercent: 1, memoryPercent: 7 },
  }) as unknown as GetCurrentStateResponse;

const show = (provider: ProviderRef, state: GetCurrentStateResponse | null = report("ACTIVE")) =>
  render(<PairedMachinesCard providers={[provider]} states={{ [ID]: state }} nowMs={NOW} />)
    .container;
const badge = () => screen.getByTestId("paired-machine-status");
const says = (cannot_build?: string, provider = mac, state = report("PAUSED_BANDWIDTH_CAP")) =>
  render(
    <PairedMachinesCard
      providers={[provider]}
      states={{ [ID]: state }}
      macs={cannot_build === undefined ? {} : { [ID]: { cannot_build } }}
      nowMs={NOW}
    />,
  ).container;

afterEach(cleanup);

describe("PairedMachinesCard", () => {
  it("says of a Mac that builds what it can do, and what still has to come", () => {
    const page = show(mac, report("PAUSED_BANDWIDTH_CAP"));
    expect(screen.getByRole("heading")).toHaveTextContent("Your Mac");
    expect(screen.getByTestId("paired-machine-name")).toHaveTextContent("Studio-Mac");
    expect(badge()).toHaveTextContent(/^Online$/);
    expect(page).toHaveTextContent(
      "Customers can use it for builds of iPhone apps and phones in the browser.",
    );
    expect(page).toHaveTextContent("prepares itself for an hour or more, and gets no order before that");
    expect(page).toHaveTextContent("run there: iogridd status");
    expect(page).toHaveTextContent("1 % of its processors, 7 % of its memory");
    // Without an answer of the server neither is known.
    expect(page).not.toHaveTextContent(/Takes orders|is checked|not checked/i);
    expect(page).not.toHaveTextContent(/paused|bandwidth|traffic|daemon|scheduler/i);
    expect(page).not.toHaveTextContent("94d8");
    expect(screen.queryByTestId("install-command")).toBeNull();
    expect(screen.getAllByTestId("paired-machine-small").map((l) => l.textContent)).toEqual([
      "macOS 26.5.1 Tahoe · arm64 · iogrid 0.1.6",
      "Apple M4 · 10 processors · 24 GB memory",
      expect.stringMatching(/^Added .*2026/),
    ]);
  });

  it.each<[string, string | undefined, RegExp, string, RegExp]>([
    ["ready", "", /^Ready for orders$/, "good",
      /Customers can use it for builds of iPhone apps and phones in the browser\..*earns you 0\.425 GRID/],
    ["preparing", "preparing: this Mac has no image yet: fetching macOS, 34 %", /^Prepares itself$/, "waits",
      /an hour or more\. Leave it switched on and awake\..*says now: this Mac has no image yet: fetching macOS, 34 %/],
    ["in trouble", "the disk is full", /^Cannot take orders$/, "bad",
      /What it says: the disk is full.*tries again by itself.*iogridd status/],
    ["silent about work", undefined, /^Online, takes no orders yet$/, "waits", /has not asked for work/],
  ])("tells how far a Mac is that said yes: %s", (_, cannotBuild, label, tone, text) => {
    const page = says(cannotBuild);
    expect(badge()).toHaveTextContent(label);
    expect(badge()).toHaveAttribute("data-status", tone);
    expect(page).toHaveTextContent(text);
    if (tone !== "good") expect(page).not.toHaveTextContent(/Customers can use it|earns you/);
  });

  it("does not say of a Mac that nobody has checked that it is ready for all orders", () => {
    const page = says("", { ...mac, buildCheck: { askedAt: "2026-12-20T10:00:00Z" } });
    expect(badge()).toHaveTextContent(/^Ready for public builds$/);
    expect(badge()).toHaveAttribute("data-status", "waits");
    expect(page).toHaveTextContent("Customers can use it for builds of apps whose code is public.");
    expect(page).not.toHaveTextContent("phones in the browser");
    cleanup();
    const checked = says("", { ...mac, buildCheck: { checked: true } });
    expect(badge()).toHaveTextContent(/^Ready for orders$/);
    expect(badge()).toHaveAttribute("data-status", "good");
    expect(checked).toHaveTextContent("builds of iPhone apps and phones in the browser");
  });

  it("says first what keeps it away from orders, whatever it said before", () => {
    says("", { ...mac, lastSeenAt: "2026-12-20T11:54:00Z" });
    expect(badge()).toHaveTextContent(/^Off or offline since/);
    cleanup();
    says("", mac, report());
    expect(badge()).toHaveTextContent(/^Paused$/);
    cleanup();
    says("", { ...mac, status: "PROVIDER_STATUS_SUSPENDED" });
    expect(badge()).toHaveTextContent(/^Stopped by iogrid$/);
  });

  it.each(["PAUSED_CPU_CAP", "PAUSED_MEMORY_CAP", "PAUSED_OUTSIDE_CALENDAR", "PAUSED_USER_ACTIVE"])(
    "does not call a limit a pause: %s",
    (state) => {
      show(mac, report(state));
      expect(badge()).toHaveTextContent(/^Online$/);
    },
  );

  it("names the traffic of a machine that lends some, how much it was, and that it is not paid", () => {
    const page = show(mac, report("ACTIVE", "5000000000"));
    expect(page).toHaveTextContent(
      "Customers can use it for builds of iPhone apps and phones in the browser, and for internet traffic, which is not paid yet.",
    );
    expect(page).toHaveTextContent("Internet traffic this month: 4.7 GB");
    cleanup();
    // The limit is reached and not zero.
    expect(show(mac, report("PAUSED_BANDWIDTH_CAP", "50000000000"))).toHaveTextContent(
      "and for internet traffic",
    );
  });

  it.each<[string, ProviderRef, GetCurrentStateResponse | null, RegExp, RegExp]>([
    ["paused by its owner", mac, report(), /^Paused$/, /run there: iogridd resume/],
    ["silent", { ...mac, lastSeenAt: "2026-12-20T11:54:00Z" }, report("ACTIVE"),
      /^Off or offline since .*20/, /switched on, awake and online.*FileVault.*remove the machine here too/],
    ["never heard", { ...mac, lastSeenAt: null }, report("ACTIVE"), /^Not seen yet$/, /switched on/],
    ["suspended", { ...mac, status: "PROVIDER_STATUS_SUSPENDED" }, report("ACTIVE"),
      /^Stopped by iogrid$/, /support@iogrid\.org/],
    ["new", { ...mac, capabilities: {}, hostInfo: { platform: "PLATFORM_MACOS" } }, report("ACTIVE"),
      /^Connected$/, /has not said yet/],
  ])("says why a machine takes nothing, and what to do: %s", (_, provider, state, label, why) => {
    const page = show(provider, state);
    expect(badge()).toHaveTextContent(label);
    expect(page).toHaveTextContent(why);
    expect(page).not.toHaveTextContent(/Takes orders|Customers can use it/);
  });

  // An older program offers internet traffic from the first minute on, and nobody pays for that yet.
  const lent = { supportedWorkloadTypes: ["WORKLOAD_TYPE_BANDWIDTH"] };
  const host = (more: object) => ({
    ...mac,
    capabilities: lent,
    hostInfo: { ...mac.hostInfo, ...more },
  });
  it.each<[string, ProviderRef, RegExp, boolean]>([
    ["too little memory", host({ totalMemoryMib: "8192" }),
      /needs 16 GB of memory, and this Mac has 8\. Today it earns nothing/, false],
    ["an Intel processor", host({ architecture: "ARCHITECTURE_AMD64" }),
      /needs an Apple chip, and this Mac has none\. Today it earns nothing/, false],
    ["an old macOS", host({ osVersion: "macOS 14.6 Sonoma" }),
      /needs macOS 15 or newer, and this Mac has 14\. Today it earns nothing.*update macOS/, true],
    ["a no to builds", host({}), /switched off on it.*To switch it on, run this on the Mac/, true],
    ["a no to builds, and nothing known of the Mac", { ...mac, capabilities: lent, hostInfo: { platform: "PLATFORM_MACOS" } },
      /switched off on it/, true],
    ["no Mac", host({ platform: "PLATFORM_LINUX" }), /needs a Mac with an Apple chip.*Today it earns nothing/, false],
  ])("never shows a machine that earns nothing as one that takes orders: %s", (_, provider, why, command) => {
    const page = show(provider);
    const small = /Today it earns/.test(why.source);
    expect(badge()).toHaveTextContent(small ? /^Connected$/ : /^Online, earns nothing$/);
    expect(badge()).toHaveAttribute("data-status", small ? "neutral" : "waits");
    expect(page).toHaveTextContent("Customers can use it for internet traffic, which is not paid yet.");
    expect(page).toHaveTextContent(why);
    expect(page).not.toHaveTextContent(/Takes orders|not open yet/);
    if (command) {
      expect(screen.getByTestId("install-command")).toHaveTextContent(
        `curl -fsSL ${window.location.origin}/install/mac | IOGRID_IOS_RUNNER=tart sh`,
      );
      expect(screen.getByRole("link", { name: "What you agree to with it" })).toHaveAttribute("href", "/macs/new");
    } else {
      expect(screen.queryByTestId("install-command")).toBeNull();
    }
  });

  // Its program has a switch for the connection, and that is off.
  it.each([
    ["8192", /^Connected$/, "this Mac has 8. It is ready for sharing its network; that is not open yet"],
    ["24576", /^Takes no orders$/, "To switch it on, click the ioGrid icon at the top of its screen."],
  ])("says of one with the switches what it is ready for: %s MiB", (totalMemoryMib, label, text) => {
    const page = show({ ...host({ totalMemoryMib, daemonVersion: "0.1.7" }), capabilities: {} });
    expect(badge()).toHaveTextContent(label);
    expect(page).toHaveTextContent(text);
    expect(page).not.toHaveTextContent("Customers can use it");
  });

  it("says so when it lends nothing at all", () => {
    const page = show({ ...mac, capabilities: lent }, report("PAUSED_BANDWIDTH_CAP"));
    expect(badge()).toHaveTextContent(/^Takes no orders$/);
    expect(page).toHaveTextContent("Customers cannot use it: nothing is switched on.");
    expect(page).toHaveTextContent("switched off on it");
    cleanup();
    // One of today says that it can do nothing, once it has reported in.
    const off = show({ ...mac, capabilities: {} }, report("ACTIVE"));
    expect(badge()).toHaveTextContent(/^Takes no orders$/);
    expect(off).toHaveTextContent("nothing is switched on");
  });

  it("shows several machines in their order, and nothing without one", () => {
    const pc: ProviderRef = {
      ...mac,
      id: { value: "2" },
      displayName: "Attic",
      hostInfo: { platform: "PLATFORM_WINDOWS" },
    };
    const { rerender, container } = render(
      <PairedMachinesCard providers={[mac, { ...mac, id: { value: "3" }, displayName: "Desk" }]} nowMs={NOW} />,
    );
    expect(screen.getByRole("heading")).toHaveTextContent("Your Macs");
    rerender(<PairedMachinesCard providers={[mac, pc]} nowMs={NOW} />);
    expect(screen.getByRole("heading")).toHaveTextContent("Your machines");
    expect(screen.getAllByTestId("paired-machine-name").map((n) => n.textContent)).toEqual([
      "Studio-Mac",
      "Attic",
    ]);
    for (const none of [[], null, undefined]) {
      rerender(<PairedMachinesCard providers={none} />);
      expect(container).toBeEmptyDOMElement();
    }
  });
});

it("goes on with Android while the iPhone has no room", () => {
  const one = { [ID]: { cannot_build: "", cannot_fetch: "too little space: 49 GB free, 123 GB needed" } };
  const page = render(<PairedMachinesCard providers={[mac]} states={{}} macs={one} nowMs={NOW} />).container;
  expect(badge()).toHaveTextContent("Ready for Android");
  expect(page).toHaveTextContent("The iPhone has no room yet. It needs 123 GB free, and this Mac has 49: make 74 GB free.");
});

it("says that a Mac takes over a change", () => {
  const one = { [ID]: { cannot_build: "it takes over your new choice when the last customer has ended", renews: true } };
  const page = render(<PairedMachinesCard providers={[mac]} states={{}} macs={one} nowMs={NOW} />).container;
  expect(badge()).toHaveTextContent("Takes over your change");
  expect(page).toHaveTextContent("The last build there goes to its end, and open phones are saved.");
  expect(page).not.toHaveTextContent("What it says");
});

it("says how much room a Mac still needs", () => {
  const page = says("too little space: 49 GB free, 123 GB needed");
  expect(badge()).toHaveTextContent("Needs more room");
  expect(page).toHaveTextContent("It needs 123 GB free, and this Mac has 49: make 74 GB free.");
  expect(page).toHaveTextContent("goes on by itself");
  cleanup();
  // The disk is not what it waits for.
  says("too little space: 130 GB free, 123 GB needed");
  expect(badge()).toHaveTextContent("Cannot take orders");
});

describe("machineName", () => {
  const of = (displayName: string, hostInfo = mac.hostInfo) =>
    machineName({ ...mac, displayName, hostInfo });

  it.each([
    ["Studio Mac", "Studio Mac"],
    ["Studio-Mac.local", "Studio-Mac"],
    ["Studio-Mac.local (2)", "Studio-Mac (2)"],
    ["Mac no. 5", "Mac no. 5"],
  ])("keeps a name that its owner gave: %s", (reported, name) => {
    expect(of(reported)).toEqual({ name });
  });

  it.each(["ip-10-0-0-7.example.internal", "ip-10-0-0-7", "host7.example.net (2)"])(
    "makes one for a name of the network, which stays as small print: %s",
    (technical) => {
      expect(of(technical)).toEqual({ name: "Mac with M4", technical });
      expect(of(technical, { platform: "PLATFORM_LINUX", cpuModel: "Some CPU" }).name).toBe("Linux computer");
      expect(of(technical, null).name).toBe("Your machine");
    },
  );
});
