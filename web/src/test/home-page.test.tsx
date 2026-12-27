/**
 * Home, for whoever is signed in: what comes in, one balance, what goes out. The numbers and words come from
 * the calls of today, put together as the server does it, and each part may fail alone.
 */
import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Home } from "@/components/home/home";
import { Frame } from "@/components/layout/frame";
import * as api from "@/lib/api";
import { ApiError, type ApiClient } from "@/lib/api";
import { clock } from "@/lib/phones";
import { withHome } from "./home-answer";

const OWN = "22222222-2222-4222-8222-222222222222";
const PERSON = "11111111-1111-4111-8111-111111111111";
let all = [{ id: OWN, name: "sam", own: true }];
vi.mock("@/lib/use-workspace", () => ({
  useWorkspace: () => ({ id: OWN, error: null, person: PERSON, all }),
  useWorkspaceLink: () => (href: string) => href,
}));
let at = "/home";
vi.mock("next/navigation", () => ({ useSearchParams: () => new URLSearchParams(), usePathname: () => at, useRouter: () => ({}) }));
vi.mock("next-auth/react", () => ({ signOut: vi.fn() }));

const grid = (n: number) => String(BigInt(Math.round(n * 1000)) * 1_000_000n);
const sum = (amount: number, builds = 1) => ({ amount: grid(amount), builds });
const nothing = { waiting: sum(0, 0), payable: sum(0, 0), earned: sum(0, 0) };
const earnings = (more: object = {}) => ({
  network: "devnet", share: 85, earned: sum(78, 4), held: sum(0, 0), waiting: sum(8), payable: sum(70), in_payout: sum(0, 0), paid: sum(0, 0), stopped: false, payouts: [], ...more,
});
const books = (available: number, more: object = {}) => ({
  available: grid(available), reserved: "0", frozen: false, price_per_minute: grid(0.5), low: false,
  lines: available ? [{ id: 1, at: "2026-12-26T12:51:00Z", kind: "topup", amount: grid(available), test: true }] : [], ...more,
});
const MAC = "33333333-3333-4333-8333-333333333333";
const mac = (more: object = {}) => ({
  id: { value: MAC },
  displayName: "Mac mini",
  status: "PROVIDER_STATUS_ACTIVE",
  lastSeenAt: new Date(Date.now() - 4_000).toISOString(),
  hostInfo: { platform: "PLATFORM_MACOS", architecture: "ARCHITECTURE_ARM64", totalMemoryMib: "16384", osVersion: "macOS 26.1", daemonVersion: "0.1.8" },
  capabilities: { supportedWorkloadTypes: ["WORKLOAD_TYPE_IOS_BUILD"], iosBuildEnabled: true },
  buildCheck: { checked: true },
  ...more,
});
const dashboard = (providers: object[] = [mac()], running: object[] = [], says: object = { cannot_build: "" }) => ({
  has_provider: providers.length > 0, providers, running, macs: Object.fromEntries(providers.map((p) => [(p as ReturnType<typeof mac>).id.value, says])),
});
const order = (more: object = {}) => ({ build_id: "b", provider_id: MAC, phone: true, minutes: 14, charged: grid(7), own: false, ...more });
const phone = (more: object = {}) => ({
  id: "a".repeat(32), name: "My iPhone", app: "Shop", platform: "ios", stays: true, state: "running", opening: { state: "running", number: 1 },
  cost: { price_per_minute: grid(0.5), low_price_per_minute: grid(0.01), first_minutes: 20, first_minutes_left: 6, day_ends_at: "2026-12-27T12:00:00Z", minutes: 200, storage_per_day: "0", storage_gb: 0, gb_day: grid(0.1) },
  ...more,
});
const phones = (...list: object[]) => ({ phones: list, platforms: ["ios"], credit: { balance: grid(100), available: grid(100), frozen: false, prices_per_minute: { ios: grid(0.5) } } });

const BALANCE = "/api/v1/customer/billing/balance";
const EARNED = "/api/v1/provide/earnings";
const DASHBOARD = "/api/v1/provide/dashboard";
const PHONES = "/api/v1/customer/phones";
let answers: Record<string, unknown>;
const get = vi.fn(async (path: string) => {
  const answer = answers[path.split("?")[0]!];
  if (answer === undefined) throw new ApiError(503, "unavailable", "");
  if (answer instanceof Error) throw answer;
  return answer;
});
const post = vi.fn();
const put = vi.fn();

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  window.localStorage.clear();
  at = "/home";
  all = [{ id: OWN, name: "sam", own: true }];
  answers = { [BALANCE]: books(100), [EARNED]: earnings(), [DASHBOARD]: dashboard([mac()], [order()]), [PHONES]: phones(phone()) };
  vi.spyOn(api, "browserApi").mockReturnValue({ get: withHome(get), post, put } as unknown as ApiClient);
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.restoreAllMocks();
  get.mockClear();
  post.mockReset();
  put.mockReset();
});

const passes = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));
async function open() {
  const page = render(
    <Frame me="Sam">
      <Home />
    </Frame>,
  );
  await passes(0);
  await passes(0);
  return page;
}
const comes = () => screen.getByRole("region", { name: "What comes in" });
const goes = () => screen.getByRole("region", { name: "What goes out" });
const plate = () => screen.getByRole("region", { name: "Balance" });
const bar = () => within(screen.getByRole("navigation", { name: "Main" })).getAllByRole("link");
const text = (e: Element) => e.textContent!.replace(/\s+/g, " ").trim();
const says = (e: HTMLElement) => [...e.querySelectorAll("h2, p")].map(text).join(" ");

describe("home", () => {
  it("shows whoever has a Mac that earns and a phone that runs one balance, without choosing a side", async () => {
    await open();
    expect(screen.getByTestId("balance")).toHaveTextContent(/^178$/);
    expect(screen.getByTestId("bar-balance")).toHaveTextContent(/^178$/);
    expect(plate()).toHaveTextContent("100 bought + 78 earned");
    expect(plate()).toHaveTextContent("test money");
    expect(plate()).not.toHaveTextContent("on its way");
    expect(within(comes()).getByRole("link", { name: /Mac mini is earning\./ })).toHaveAttribute("href", `/macs/${MAC}`);
    expect(comes()).toHaveTextContent("+5.95 so far");
    expect(comes()).toHaveTextContent("Somebody’s phone, 14 minutes so far.");
    expect(within(goes()).getByRole("link", { name: /My iPhone is open\./ })).toHaveAttribute("href", "/phones");
    expect(goes()).toHaveTextContent("−0.5 a minute");
    expect(plate()).toHaveTextContent("Two things are on.");
    expect(bar().map(text)).toEqual(["Mac earns", "178 GRID", "Phone is open"]);
    for (const word of [/provider/i, /customer/i, /switch side/i]) expect(document.body).not.toHaveTextContent(word);
  });

  it("asks once for all of it", async () => {
    await open();
    for (const path of [BALANCE, EARNED, DASHBOARD, PHONES]) expect(get.mock.calls.filter(([p]) => p.split("?")[0] === path), path).toHaveLength(1);
    await passes(20_000);
    expect(get.mock.calls.filter(([p]) => p.startsWith(BALANCE))).toHaveLength(2);
  });

  it("sets apart what is on its way as soon as earned GRID are in the balance, and says once why the number fell", async () => {
    await open();
    cleanup();
    answers[BALANCE] = books(170);
    answers[EARNED] = earnings({ payable: sum(0, 0), in_balance: grid(70) });
    await open();
    expect(screen.getByTestId("balance")).toHaveTextContent(/^170$/);
    expect(plate()).toHaveTextContent("100 bought + 70 earned");
    expect(plate()).toHaveTextContent("+8 on its way");
    expect(plate()).toHaveTextContent("the number is smaller. Nothing is lost.");
    cleanup();
    vi.setSystemTime(Date.now() + 25 * 3_600_000);
    answers[DASHBOARD] = dashboard([mac({ lastSeenAt: new Date().toISOString() })]);
    await open();
    expect(plate()).toHaveTextContent("+8 on its way");
    expect(plate()).not.toHaveTextContent("smaller");
  });

  it("says it too to whoever knows the number from the pages with two sides", async () => {
    document.cookie = "iogrid-side=customer; path=/";
    try {
      answers[EARNED] = earnings({ payable: sum(0, 0), in_balance: grid(70) });
      await open();
      expect(plate()).toHaveTextContent("+8 on its way");
      expect(plate()).toHaveTextContent("the number is smaller. Nothing is lost.");
      cleanup();
      window.localStorage.clear();
      // Nothing was on its way when he came: his number has not changed, and does not later.
      answers[EARNED] = earnings({ waiting: sum(0, 0), payable: sum(0, 0), in_balance: grid(70) });
      await open();
      cleanup();
      answers[EARNED] = earnings({ payable: sum(0, 0), in_balance: grid(70) });
      await open();
      expect(plate()).toHaveTextContent("+8 on its way");
      expect(plate()).not.toHaveTextContent("smaller");
    } finally {
      document.cookie = "iogrid-side=; path=/; max-age=0";
    }
  });

  it("does not speak of a smaller number to whoever never saw the larger one", async () => {
    answers[EARNED] = earnings({ payable: sum(0, 0), in_balance: grid(70) });
    await open();
    expect(plate()).not.toHaveTextContent("smaller");
  });

  it("asks whoever is paid to his wallet once whether what he earns shall stay here", async () => {
    answers[EARNED] = earnings({ in_balance: "0", goes_to: "wallet" });
    await open();
    expect(screen.getByTestId("balance")).toHaveTextContent(/^100$/);
    expect(plate()).toHaveTextContent("+78 on its way to your wallet");
    put.mockRejectedValueOnce(new ApiError(503, "unavailable", ""));
    expect(plate()).toHaveTextContent("Your Mac’s GRID go to your wallet. Keep them here, so that you can use them?");
    fireEvent.click(within(plate()).getByRole("button", { name: "Keep them here" }));
    await passes(0);
    expect(within(plate()).getByRole("alert")).toHaveTextContent("Nothing was changed.");

    put.mockResolvedValueOnce({ goes_to: "balance", wallet: true });
    answers[EARNED] = earnings({ in_balance: "0", goes_to: "balance" });
    fireEvent.click(within(plate()).getByRole("button", { name: "Keep them here" }));
    await passes(0);
    await passes(0);
    expect(put).toHaveBeenLastCalledWith("/api/v1/provide/earnings/choice", { goes_to: "balance" });
    expect(plate()).not.toHaveTextContent("your wallet");
    expect(plate()).toHaveTextContent("+78 on its way");
    expect(document.body).toHaveTextContent("From now on they come here. What is in your wallet stays there.");
  });

  it("does not ask again whoever leaves it, and asks nobody else", async () => {
    answers[EARNED] = earnings({ in_balance: "0", goes_to: "wallet" });
    await open();
    fireEvent.click(within(plate()).getByRole("button", { name: "Leave it" }));
    expect(plate()).not.toHaveTextContent("Keep them here");
    expect(put).not.toHaveBeenCalled();
    cleanup();
    await open();
    expect(plate()).toHaveTextContent("+78 on its way to your wallet");
    expect(plate()).not.toHaveTextContent("Keep them here");
    window.localStorage.clear();
    for (const other of [earnings(), earnings({ in_balance: grid(70), goes_to: "balance" }), earnings({ ...nothing, earned: sum(0, 0), in_balance: "0", goes_to: "wallet" })]) {
      cleanup();
      answers[EARNED] = other;
      await open();
      expect(plate()).not.toHaveTextContent("Keep them here");
    }
  });

  it("has no sum while a part of it is missing, and the rest works", async () => {
    delete answers[EARNED];
    await open();
    expect(screen.queryByTestId("balance")).toBeNull();
    expect(plate()).toHaveTextContent("100 bought");
    expect(plate()).toHaveTextContent("so there is no sum");
    expect(screen.getByTestId("bar-balance")).toHaveTextContent(/^–$/);
    expect(comes()).toHaveTextContent("Mac mini is earning.");
    expect(goes()).toHaveTextContent("My iPhone is open.");
    cleanup();
    answers = { [BALANCE]: books(100), [EARNED]: earnings() };
    await open();
    expect(screen.getByTestId("balance")).toHaveTextContent(/^178$/);
    expect(comes()).toHaveTextContent("They do not answer right now.");
    expect(goes()).toHaveTextContent("They are not lost");
    expect(document.body).not.toHaveTextContent(/No phone yet|No Mac yet|Open a phone/);
    cleanup();
    answers = {};
    await open();
    expect(plate()).toHaveTextContent("Your GRID are safe");
    expect(plate()).not.toHaveTextContent(/\d/);
  });

  it("keeps the last number with its time when there is no answer any more", async () => {
    await open();
    answers = {};
    await passes(20_000);
    expect(screen.getByTestId("bar-balance")).toHaveTextContent(/^178$/);
    expect(text(bar()[1]!)).toMatch(/^178 at \d\d:\d\d/);
    expect(plate()).toHaveTextContent(/This was so at \d\d:\d\d/);
  });

  it("leads to the sign-in and back, and never to a 0, when he was signed out meanwhile", async () => {
    await open();
    const go = vi.fn();
    vi.stubGlobal("location", { ...window.location, pathname: "/home", search: "?workspace=w", assign: go });
    vi.spyOn(api, "browserApi").mockReturnValue({ get: async () => Promise.reject(new ApiError(401, "unauthenticated", "")) } as unknown as ApiClient);
    await passes(20_000);
    expect(go).toHaveBeenCalledWith("/in?to=%2Fhome%3Fworkspace%3Dw&error=SignedOut");
    expect(document.body).not.toHaveTextContent(/178|\b0 GRID/);
    vi.unstubAllGlobals();
  });
});

describe("the last lines", () => {
  it("say when it was as the page Balance does: a sentence, then a day of its own", async () => {
    vi.setSystemTime(new Date(2026, 11, 28, 12));
    const at = (day: number) => new Date(2026, 11, day, 9, 5).toISOString();
    answers[BALANCE] = books(100, {
      lines: [
        { id: 4, at: at(28), kind: "send", amount: grid(-1), ends_in: "9zVU" },
        { id: 3, at: at(27), kind: "earned", amount: grid(5), phones: 1 },
        { id: 2, at: at(26), kind: "grant", amount: grid(50) },
        { id: 1, at: at(25), kind: "storage", amount: grid(-0.1) },
      ],
    });
    await open();
    const last = within(screen.getByRole("heading", { name: "In and out" }).closest("section")!);
    const lines = last.getAllByRole("listitem").map((li) => text(li.querySelector(".w span")!));
    expect(lines).toEqual([
      `The wallet that ends in 9zVU. Today, ${clock(at(28))}`,
      "Worked for one phone. Yesterday",
      `From ioGrid. 26 December, ${clock(at(26))}`,
      "Kept for a day. 25 December",
    ]);
  });
});

describe("an account that is stopped", () => {
  it("is offered nothing to buy and nothing to send, and reads whom to write to", async () => {
    answers[BALANCE] = books(100, { frozen: true });
    await open();
    expect(plate()).toHaveTextContent("Your GRID cannot be used right now. Write to us, and we tell you why.");
    expect(within(plate()).getByRole("link", { name: "Write to us" })).toHaveAttribute("href", "/help");
    for (const name of ["Buy", "Send"]) expect(within(plate()).queryByRole("link", { name })).toBeNull();
    cleanup();
    answers[BALANCE] = books(100);
    await open();
    for (const name of ["Buy", "Send"]) expect(within(plate()).getByRole("link", { name })).toBeVisible();
    expect(plate()).not.toHaveTextContent("cannot be used");
  });
});

describe("what a Mac says", () => {
  const LATE = { lastSeenAt: new Date(Date.now() - 20 * 60_000).toISOString() };
  it.each([
    ["ready", mac(), { cannot_build: "" }, "Mac mini is ready. Nobody needs it right now.", "Mac is ready"],
    ["silent", mac(LATE), { cannot_build: "" }, "Mac mini is silent. No sign since", "Mac is silent"],
    ["paused at the Mac itself", mac(), { cannot_build: "you have paused this machine" }, "Mac mini is paused. It was paused at the Mac itself.", "Mac is paused"],
    ["paused on the website", mac(), { cannot_build: "you have paused this machine on the website" }, "Mac mini is paused. You paused it. It takes no work until you say so.", "Mac is paused"],
    ["getting ready", mac(), { cannot_build: "preparing: this Mac has no image yet: making the image for Xcode 26.6" }, "Mac mini is getting ready. That takes an hour or more.", "Mac gets ready"],
    ["not looked at yet", mac({ buildCheck: { checked: false } }), { cannot_build: "" }, "Mac mini waits for our look.", "Mac ask us to look"],
    ["being looked at", mac({ buildCheck: { checked: false, askedAt: "2026-12-26T08:00:00Z" } }), { cannot_build: "" }, "We look at Mac mini. You asked", "Mac we look at it"],
    ["without a place for it", mac(), { cannot_build: "Xcode is missing" }, "Mac mini cannot work right now. It says: Xcode is missing.", "Mac not now"],
    ["switched off for orders", mac({ capabilities: { supportedWorkloadTypes: ["WORKLOAD_TYPE_BANDWIDTH"] } }), undefined, "Mac mini is switched off.", "Mac is off"],
    ["too small", mac({ capabilities: { supportedWorkloadTypes: ["WORKLOAD_TYPE_BANDWIDTH"] }, hostInfo: { ...mac().hostInfo, totalMemoryMib: "8192" } }), undefined, "Mac mini is connected.", "Mac is connected"],
  ])("%s", async (_, one, said, headline, short) => {
    answers[DASHBOARD] = dashboard([one], [], said);
    await open();
    expect(says(comes())).toContain(headline);
    expect(text(bar()[0]!)).toBe(short);
    expect(comes()).not.toHaveTextContent(/resting|battery|using it|In \d+ minutes/);
  });

  it("earns nothing with a phone of its own owner", async () => {
    answers[DASHBOARD] = dashboard([mac()], [order({ own: true })]);
    await open();
    expect(says(comes())).toContain("Mac mini runs your phone. Your own phone on your own Mac: it costs you nothing, and brings nothing.");
    expect(comes()).not.toHaveTextContent("so far");
  });

  it("several, the silent one with its name", async () => {
    const other = mac({ id: { value: "4".repeat(36) }, displayName: "Studio", ...LATE });
    answers[DASHBOARD] = dashboard([mac(), other], [order()]);
    await open();
    expect(within(comes()).getByRole("link", { name: "One of two Macs earns." })).toHaveAttribute("href", "/macs");
    expect(comes()).toHaveTextContent("Studio is silent.");
    expect(text(bar()[0]!)).toBe("Macs 1 of 2 earn");
  });
});

describe("Pause", () => {
  it("is there for the one thing that is on, and stands for both in the middle", async () => {
    answers[PHONES] = phones(phone({ state: "paused", opening: undefined }));
    await open();
    fireEvent.click(within(comes()).getByRole("button", { name: "Pause Mac mini" }));
    expect(post).toHaveBeenCalledWith(`/api/v1/provide/machines/${MAC}/pause`, { on: true });
    expect(comes()).toHaveTextContent("Mac mini is paused.");
    expect(within(comes()).getByRole("button", { name: "Go on Mac mini" })).toBeInTheDocument();
    cleanup();
    post.mockReset();
    answers[PHONES] = phones(phone());
    await open();
    expect(within(comes()).queryByRole("button", { name: /Pause/ })).toBeNull();
    fireEvent.click(within(plate()).getByRole("button", { name: "Pause all" }));
    await passes(0);
    expect(post.mock.calls.map(([path]) => path)).toEqual([`${PHONES}/${"a".repeat(32)}/pause?workspace_id=${OWN}`, `/api/v1/provide/machines/${MAC}/pause`]);
  });
});

describe("the phones", () => {
  it("are paused at once, and open again when the service says no", async () => {
    let say: (e?: unknown) => void = () => {};
    post.mockImplementation(() => new Promise((_, fails) => (say = fails)));
    await open();
    fireEvent.click(within(goes()).getByRole("button", { name: /^Pause/ }));
    expect(post).toHaveBeenCalledWith(`${PHONES}/${"a".repeat(32)}/pause?workspace_id=${OWN}`);
    expect(goes()).toHaveTextContent("My iPhone is being saved.");
    await act(async () => say(new ApiError(503, "busy", "")));
    expect(goes()).toHaveTextContent("My iPhone is open.");
    expect(screen.getAllByRole("status").map((s) => s.textContent)).toContain("Too much is going on right now. Try again in a minute.");
  });

  it("stand with the open ones first, and a temporary one is not paused from here", async () => {
    answers[PHONES] = phones(phone({ id: "b".repeat(32), name: "Old one", state: "paused", opening: undefined }), phone({ stays: false }));
    await open();
    expect(goes()).toHaveTextContent("My iPhone is open.");
    expect(within(goes()).queryByRole("button", { name: /^Pause/ })).toBeNull();
    // The first one's button is there twice, for a mobile and for a computer, and one of them is hidden.
    expect(within(goes()).getAllByRole("button").map((b) => text(b))).toEqual([expect.stringMatching(/^Go in/), expect.stringMatching(/^Open/), expect.stringMatching(/^Go in/)]);
  });

  it("lead with too little GRID to the page of that phone, where paying opens it", async () => {
    const his = phones(phone({ state: "paused", opening: undefined }));
    answers[PHONES] = { ...his, credit: { ...his.credit, balance: "0", available: "0" } };
    await open();
    const buys = within(goes()).getAllByRole("link", { name: "Buy to open My iPhone" });
    for (const link of buys) expect(link).toHaveAttribute("href", `/phones/${"a".repeat(32)}?workspace=${OWN}`);
    expect(within(goes()).queryByRole("button", { name: /^Open/ })).toBeNull();
  });

  it("cost nothing by a press on a picture", async () => {
    answers[PHONES] = phones(phone({ state: "paused", opening: undefined }));
    await open();
    expect(goes()).toHaveTextContent("My iPhone is paused.");
    for (const link of within(goes()).getAllByRole("link")) expect(link).toHaveAttribute("href", "/phones");
  });
});

describe("whoever has nothing yet", () => {
  beforeEach(() => {
    answers = { [BALANCE]: books(0), [EARNED]: earnings(nothing), [DASHBOARD]: dashboard([]), [PHONES]: phones() };
  });

  it("is offered both, and hears what a phone costs before he has something to spend", async () => {
    await open();
    expect(screen.getByTestId("balance")).toHaveTextContent(/^0$/);
    expect(plate()).toHaveTextContent("Nothing yet.");
    expect(within(goes()).getByRole("link", { name: "See what one costs" })).toHaveAttribute("href", "/phones");
    expect(within(comes()).getByRole("link", { name: "Connect a Mac" })).toHaveAttribute("href", "/macs/new");
    expect(within(comes()).getByRole("link", { name: /Have a Mac\?/ })).toHaveAttribute("href", "/macs/new");
    expect(screen.getByRole("heading", { name: "How it hangs together" })).toBeVisible();
    expect(bar().map(text)).toEqual(["Macs none yet", "0 GRID", "Phones none yet"]);
  });

  it("opens one with what he has as soon as there is something", async () => {
    answers[BALANCE] = books(25);
    answers[DASHBOARD] = dashboard([mac()]);
    await open();
    expect(within(goes()).getByRole("link")).toHaveTextContent("No phone yet. Open one with what you have");
    cleanup();
    answers[BALANCE] = books(0);
    await open();
    expect(within(goes()).getByRole("link")).toHaveTextContent("No phone yet. See what one costs");
  });
});

it("the bar is the same on every page", async () => {
  for (const [path, here] of [["/macs/new", 0], ["/balance/earned", 1], ["/phones", 2], ["/you", -1]] as const) {
    at = path;
    render(<Frame me="Sam">x</Frame>);
    await passes(0);
    await passes(0);
    expect(bar().map(text)).toEqual(["Mac earns", "178 GRID", "Phone is open"]);
    expect(bar().findIndex((l) => l.getAttribute("aria-current") === "page")).toBe(here);
    expect(screen.getByRole("link", { name: "You, Sam" })).toHaveAttribute("href", "/you");
    cleanup();
  }
});
