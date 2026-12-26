import type { BrowserContext, Page } from "@playwright/test";

import { answersHome } from "./home";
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
  buildCheck: { checked: true },
  registeredAt: ago(3 * 24 * 60),
  lastSeenAt: ago(0),
};
const silent = {
  ...mac,
  id: { value: id(2) },
  displayName: "Studio Mac",
  buildCheck: { askedAt: ago(90), answeredAt: ago(60), reason: "The disk is nearly full." },
  lastSeenAt: ago(200),
};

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
/** An order of so many minutes that ended so long ago, and what of the owner's share is where. */
export const order = (n: number, minutes: number, ended: number, state: string, more: object = {}) => {
  const charged = (minutes * GB) / 2;
  const amount = state === "own" ? 0 : charged * 0.85;
  return {
    build_id: id(n),
    provider_id: id(1),
    from: ago(ended + minutes),
    to: ago(ended),
    minutes,
    charged: String(charged),
    amount: String(amount),
    paid: "0",
    in_payout: "0",
    payable: "0",
    waiting: "0",
    [state]: String(amount),
    state,
    running: false,
    closed_at: ago(ended),
    payable_from: ago(ended - 10),
    waits_until: state === "waiting" ? ago(ended - 10) : undefined,
    ...more,
  };
};

/** Signs in an owner of two Macs, one of them switched off, whose answers are made up. */
export async function asOwner(
  page: Page,
  context: BrowserContext,
  macs = [mac, silent],
  more: Record<string, unknown> = {},
) {
  await signIn(context, {
    id: "00000000-0000-4000-8000-0000000000aa",
    email: "alice@example.com",
  });
  const answers: Record<string, unknown> = {
    dashboard: {
      has_provider: true,
      providers: macs,
      macs: { [id(1)]: { cannot_build: "", hears: true } },
      running: [{ build_id: id(8), provider_id: id(1), phone: true, minutes: 3, charged: String(1.5 * GB), own: false }],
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
      earned: sum(3, 22.1),
      waiting: sum(2, 6.8),
      payable: sum(2, 15.3),
      held: sum(0, 0),
      in_payout: sum(0, 0),
      paid: sum(0, 0),
      next_payable_at: ago(-4),
      stopped: false,
      paying_out: { from: String(GB), every_seconds: 600 },
      payouts: [],
    },
    "earnings/wallet": { network: "devnet", wallet: null },
    "earnings/builds": {
      builds: [
        order(1, 12, 3, "waiting"),
        order(2, 9, 6, "several", { payable: String(2.125 * GB), waiting: String(1.7 * GB), waits_until: ago(-4) }),
        order(3, 1, 40, "own"),
        order(4, 31, 1500, "payable"),
      ],
      more: false,
    },
    ...more,
  };
  await answersHome(context, "**");
  await page.route("**/api/v1/provide/**", (route) => {
    const what = new URL(route.request().url()).pathname.split("/provide/")[1];
    return what in answers
      ? route.fulfill({ json: answers[what] })
      : route.fulfill({ contentType: "text/event-stream", body: ":open\n\n" });
  });
  await page.route("**/api/v1/account/wallets", (route) =>
    route.fulfill({
      json: {
        wallets: [
          {
            walletAddress: "9WzDXwBbmkg8ZTbNMqUxvQRAyrZzDsGYdLVL9zYtAWWM",
            chain: "solana",
            boundAt: ago(5000),
          },
        ],
      },
    }),
  );
}

export const oneMac = [mac];

/** Phantom as its extension puts it into a page. It signs, or refuses while `window.refuses`. */
export function withPhantom(page: Page) {
  return page.addInitScript(() => {
    const bytes = new Uint8Array(32).fill(7);
    const solana = {
      isPhantom: true,
      isConnected: false,
      publicKey: null as null | { toBytes: () => Uint8Array },
      connect: async () => {
        solana.publicKey = { toBytes: () => bytes };
        solana.isConnected = true;
      },
      disconnect: async () => {},
      on: () => {},
      off: () => {},
      signMessage: async () => {
        if ((window as { refuses?: boolean }).refuses) throw new Error("User rejected the request.");
        return { signature: new Uint8Array(64).fill(1) };
      },
    };
    Object.assign(window, { isPhantomInstalled: true, phantom: { solana } });
  });
}
