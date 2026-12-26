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

afterEach(cleanup);

describe("PairedMachinesCard", () => {
  it("shows a Mac that builds and lends no traffic as one that takes orders", () => {
    const page = show(mac, report("PAUSED_BANDWIDTH_CAP"));
    expect(screen.getByRole("heading")).toHaveTextContent("Your Mac");
    expect(screen.getByTestId("paired-machine-name")).toHaveTextContent("Studio-Mac");
    expect(badge()).toHaveTextContent(/^Takes orders$/);
    expect(page).toHaveTextContent(
      "Customers use it for builds of iPhone apps and phones in the browser.",
    );
    expect(page).toHaveTextContent("1 % of its processors, 7 % of its memory");
    expect(page).not.toHaveTextContent(/paused|bandwidth|traffic|daemon|scheduler/i);
    expect(page).not.toHaveTextContent("94d8");
    expect(screen.getAllByTestId("paired-machine-small").map((l) => l.textContent)).toEqual([
      "macOS 26.5.1 Tahoe · arm64 · iogrid 0.1.6",
      "Apple M4 · 10 processors · 24 GB memory",
      expect.stringMatching(/^Added .*2026/),
    ]);
  });

  it.each(["PAUSED_CPU_CAP", "PAUSED_MEMORY_CAP", "PAUSED_OUTSIDE_CALENDAR", "PAUSED_USER_ACTIVE"])(
    "does not call a limit a pause: %s",
    (state) => {
      show(mac, report(state));
      expect(badge()).toHaveTextContent(/^Takes orders$/);
    },
  );

  it("names the traffic of a machine that lends some, and how much it was", () => {
    const page = show(mac, report("ACTIVE", "5000000000"));
    expect(page).toHaveTextContent(
      "Customers use it for builds of iPhone apps, phones in the browser and internet traffic.",
    );
    expect(page).toHaveTextContent("Internet traffic this month: 4.7 GB");
    cleanup();
    // The limit is reached and not zero.
    expect(show(mac, report("PAUSED_BANDWIDTH_CAP", "50000000000"))).toHaveTextContent(
      "phones in the browser and internet traffic.",
    );
  });

  it.each<[string, ProviderRef, GetCurrentStateResponse | null, RegExp, RegExp]>([
    ["paused by its owner", mac, report(), /^Paused$/, /run there: iogridd resume/],
    ["silent", { ...mac, lastSeenAt: "2026-12-20T11:54:00Z" }, report("ACTIVE"),
      /^Not reachable since .*20.*\d:\d\d/, /switched on, awake and online/],
    ["never heard", { ...mac, lastSeenAt: null }, report("ACTIVE"), /^Not reachable$/, /switched on/],
    ["suspended", { ...mac, status: "PROVIDER_STATUS_SUSPENDED" }, report("ACTIVE"),
      /^Stopped by iogrid$/, /support@iogrid\.org/],
    ["new", { ...mac, capabilities: {} }, report("ACTIVE"), /^Connected$/, /has not said yet/],
    ["lends nothing",
      { ...mac, capabilities: { supportedWorkloadTypes: ["WORKLOAD_TYPE_BANDWIDTH"] } },
      report("PAUSED_BANDWIDTH_CAP"), /^Takes no orders$/, /builds are switched off/],
  ])("says why a machine takes nothing, and what to do: %s", (_, provider, state, label, why) => {
    const page = show(provider, state);
    expect(badge()).toHaveTextContent(label);
    expect(page).toHaveTextContent(why);
    expect(page).not.toHaveTextContent(/Takes orders|Customers use it/);
  });

  it("does not claim that it takes orders when its state did not arrive", () => {
    show(mac, null);
    expect(badge()).toHaveTextContent(/^Online$/);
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
