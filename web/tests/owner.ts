import type { BrowserContext, Page } from "@playwright/test";

import { signIn } from "./session";

const GB = 1_000_000_000;
const ago = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString();
const sum = (builds: number, grid: number) => ({ builds, amount: String(grid * GB) });
const id = (n: number) => `${String(n).repeat(8)}-0000-4000-8000-000000000000`;

const mac = {
  id: { value: id(1) },
  displayName: "ip-10-0-0-7.example.internal",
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
  registeredAt: ago(3 * 24 * 60),
  lastSeenAt: ago(0),
};
const silent = { ...mac, id: { value: id(2) }, displayName: "Studio Mac", lastSeenAt: ago(200) };

// It lends no internet traffic: its limit is 0, so the program says that it is reached.
const state = {
  state: "SCHEDULER_STATE_PAUSED_BANDWIDTH_CAP",
  usage: { bandwidthUsedBytesThisMonth: "0", cpuPercent: 12, memoryPercent: 41 },
};
const event = (n: number, minutes: number, metadata: object, more: object = {}) => ({
  id: { value: id(n) },
  kind: "EVENT_KIND_SCHEDULER_TRANSITION",
  occurredAt: ago(minutes),
  metadata,
  ...more,
});
const to = (name: string) => ({ from: "SCHEDULER_STATE_ACTIVE", to: `SCHEDULER_STATE_${name}` });
const build = (n: number, minutes: number, grid: number, ended: number, more: object = {}) => ({
  build_id: id(n),
  provider_id: id(1),
  minutes,
  amount: String(grid * GB),
  state: "waiting",
  closed_at: ago(ended),
  payable_from: ago(ended - 24 * 60),
  ...more,
});

/** Signs in an owner of two Macs, one of them switched off, whose answers are made up. */
export async function asOwner(page: Page, context: BrowserContext, macs = [mac, silent]) {
  await signIn(context, {
    id: "00000000-0000-4000-8000-0000000000aa",
    email: "alice@example.com",
  });
  const answers: Record<string, unknown> = {
    dashboard: {
      has_provider: true,
      providers: macs,
      state,
      recent_events: [
        event(3, 12, to("PAUSED_BANDWIDTH_CAP")),
        event(4, 90, {}, {
          kind: "EVENT_KIND_ABUSE_FLAGGED",
          destinationSummary: "198.51.100.7:25",
          category: "WORKLOAD_CATEGORY_UNSPECIFIED",
          metadata: { abuse_reason: "port 25 is closed" },
        }),
        event(5, 300, to("PAUSED_USER_ACTIVE")),
        event(6, 4000, { transition: "build_trust", trusted: "true" }),
        event(7, 4320, { transition: "paired" }),
      ],
    },
    earnings: {
      share: 85,
      network: "devnet",
      earned: sum(7, 41.65),
      waiting: sum(4, 20.4),
      payable: sum(3, 21.25),
      held: sum(0, 0),
      in_payout: sum(0, 0),
      paid: sum(0, 0),
      next_payable_at: ago(-300),
      stopped: false,
      payouts: [],
    },
    "earnings/wallet": { network: "devnet", wallet: null },
    "earnings/builds": {
      builds: [
        build(1, 12, 5.1, 3),
        build(2, 4, 1.7, 25),
        build(3, 1, 0, 40, { state: "own" }),
        build(4, 31, 13.175, 1500, { state: "payable" }),
      ],
      more: false,
    },
  };
  await page.route("**/api/v1/provide/**", (route) => {
    const what = new URL(route.request().url()).pathname.split("/provide/")[1];
    return what in answers
      ? route.fulfill({ json: answers[what] })
      : route.fulfill({ contentType: "text/event-stream", body: ":open\n\n" });
  });
}

export const oneMac = [mac];
