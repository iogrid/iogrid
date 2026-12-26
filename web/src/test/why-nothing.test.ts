import { describe, expect, it } from "vitest";
import { whyNothing } from "@/lib/why-nothing";
import type { EarningBuild, GetCurrentStateResponse, ProviderRef, RunningNow } from "@/lib/types";

const NOW = new Date(2026, 11, 26, 12, 0).getTime();
const mac = (id: string, name: string, more: Partial<ProviderRef> = {}) =>
  ({
    id: { value: id },
    displayName: name,
    status: "PROVIDER_STATUS_ACTIVE",
    hostInfo: { platform: "PLATFORM_MACOS", architecture: "ARCHITECTURE_ARM64", osVersion: "macOS 26.5", totalMemoryMib: "24576" },
    capabilities: { supportedWorkloadTypes: ["WORKLOAD_TYPE_IOS_BUILD"], iosBuildEnabled: true },
    buildCheck: { checked: true },
    lastSeenAt: new Date(NOW).toISOString(),
    ...more,
  }) as ProviderRef;
const june = new Date(2026, 5, 12, 9, 0).toISOString();
const old = mac("old", "Studio Mac", { lastSeenAt: june });
const active = { state: "SCHEDULER_STATE_ACTIVE" } as unknown as GetCurrentStateResponse;
const paused = {} as GetCurrentStateResponse;
const today = (state: string) => ({ build_id: state, state }) as EarningBuild;
const run = (own: boolean) => ({ build_id: "r", provider_id: "m", own }) as RunningNow;

/** All of them have said that they can take an order now. */
const why = (macs: ProviderRef[], builds: EarningBuild[] = [], running: RunningNow[] = [], state = active, says = "") =>
  whyNothing(
    macs,
    Object.fromEntries(macs.map((m) => [m.id?.value, state])),
    Object.fromEntries(macs.map((m) => [m.id?.value, { cannot_build: says }])),
    builds, running, NOW,
  );

describe("why nothing was earned today", () => {
  it("1: no machine runs", () => {
    expect(why([old])).toEqual({
      why: "Your Mac Studio Mac has not been seen since 12 June, so it earns nothing. Start it, or add the Mac that you use now.",
      step: "add",
    });
    expect(why([old, mac("b", "Desk", { lastSeenAt: new Date(2025, 4, 3).toISOString() })])?.why).toBe(
      "None of your Macs has been seen since 12 June, so they earn nothing. Start one, or add the Mac that you use now.",
    );
    expect(why([mac("c", "ip-10-0-0-7.example.internal", { lastSeenAt: undefined })])?.why).toMatch(/^Your Mac has not been seen yet, /);
    // Also when he used it himself before it went off, and also last year.
    expect(why([old], [today("own")])?.step).toBe("add");
    expect(why([mac("d", "Desk", { lastSeenAt: new Date(2025, 5, 12).toISOString() })])?.why).toContain("since 12 June 2025");
  });

  it("2: it runs and waits for something", () => {
    const text = (m: ProviderRef, state = active, says = "") => why([old, m], [today("own")], [], state, says);
    expect(text(mac("m", "Desk", { buildCheck: {} }))).toEqual({
      why: "Your Mac Desk runs. Until ioGrid has checked it, it gets only builds of public code, and no phones. Ask for the check below.",
      step: "said",
    });
    expect(text(mac("m", "Desk", { buildCheck: { askedAt: june } }))?.why).toContain("You have asked: the answer comes here within a day.");
    expect(text(mac("m", "Desk", { buildCheck: { askedAt: june, answeredAt: june } }))?.why).toContain("ioGrid has said no");
    expect(text(mac("m", "Desk"), paused)?.why).toMatch(/earns nothing now\. It was paused on the machine itself\. To go on, run there: iogridd resume$/);
    expect(text(mac("m", "Desk"), active, "preparing: 34 %")?.why).toContain("It gets ready for its first orders by itself.");
    const off = { capabilities: { supportedWorkloadTypes: ["WORKLOAD_TYPE_BANDWIDTH"] } } as Partial<ProviderRef>;
    expect(text(mac("m", "Desk", off))).toEqual({
      why: "Your Mac Desk runs, but earns nothing now. Building apps for customers is switched off on it. That is the work that is paid. The command that switches it on stands below.",
      step: "said",
    });
    const small = { ...off, hostInfo: { ...old.hostInfo, totalMemoryMib: "8192" } } as Partial<ProviderRef>;
    expect(text(mac("m", "Desk", small))).toMatchObject({ why: expect.stringContaining("Desk is connected. Building apps and running phones needs 16 GB of memory, and this Mac has 8. Today it earns nothing."), step: "add" });
    const nothingOn = { hostInfo: { ...small.hostInfo, daemonVersion: "0.1.7" }, capabilities: {} } as Partial<ProviderRef>;
    expect(text(mac("m", "Desk", nothingOn))?.why).toContain("this Mac has 8. It is ready for sharing its network");
    for (const more of [{ status: "PROVIDER_STATUS_SUSPENDED" }, { capabilities: {} }]) {
      expect(text(mac("m", "Desk", more as Partial<ProviderRef>))?.step).toBe("said");
    }
  });

  it("3: it runs, and only he has used it", () => {
    const own = "Your own phones and builds on your own Mac cost nothing and earn nothing.";
    expect(why([mac("m", "Desk"), old], [today("own")])).toEqual({ why: own });
    expect(why([mac("m", "Desk")], [], [run(true)])).toEqual({ why: own });
    expect(why([mac("m", "Desk")], [today("own"), today("refunded")])?.why).toBe("What ran today earned nothing. The list below says why.");
  });

  it("4: it is ready and nobody has used it", () => {
    expect(why([old, mac("m", "Desk")])).toEqual({ why: "Your Mac is ready. You earn when a customer uses it." });
    expect(why([mac("m", "Desk"), mac("n", "Attic")])).toEqual({ why: "Your Macs are ready. You earn when a customer uses one." });
  });

  it("calls none ready while nobody knows what it says", () => {
    const all = [mac("m", "Desk")];
    expect(whyNothing(all, { m: active }, null, [], [], NOW)?.why).not.toContain("ready");
    expect(whyNothing([], {}, {}, [], [], NOW)).toBeUndefined();
  });
});
