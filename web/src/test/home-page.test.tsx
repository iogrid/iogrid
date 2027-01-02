/**
 * Home, for whoever is signed in: what comes in, one balance, what goes out. The numbers and words come from
 * the calls of today, put together as the server does it, and each part may fail alone.
 */
import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Home, type HomeProps } from "@/components/home/home";
import { Frame } from "@/components/layout/frame";
import * as api from "@/lib/api";
import { ApiError, type ApiClient } from "@/lib/api";
import { monthPlace } from "@/lib/month";
import { clock } from "@/lib/phones";
import { withHome } from "./home-answer";

const OWN = "22222222-2222-4222-8222-222222222222";
const PERSON = "11111111-1111-4111-8111-111111111111";
let person = PERSON;
let id: string | null = OWN;
let chosen = "";
let all = [{ id: OWN, name: "sam", own: true }];
vi.mock("@/lib/use-workspace", () => ({
  useWorkspace: () => ({ id, error: null, person, all }),
  useChosenWorkspace: () => chosen,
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
/** It is noon when a test begins, and time goes on from there: no Mac falls silent while the file runs, and no day turns. */
const NOW = new Date(2027, 0, 2, 12).getTime();
const mac = (more: object = {}) => ({
  id: { value: MAC },
  displayName: "Mac mini",
  status: "PROVIDER_STATUS_ACTIVE",
  lastSeenAt: new Date(NOW - 4_000).toISOString(),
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
const VPN = "/api/v1/vpn/home";
const WISHES = "/api/v1/me/wishes";
let answers: Record<string, unknown>;
const get = vi.fn(async (path: string) => {
  const answer = answers[path.split("?")[0]!];
  if (answer === undefined) throw new ApiError(503, "unavailable", "");
  if (answer instanceof Error) throw answer;
  return answer;
});
const post = vi.fn();
const put = vi.fn();
const del = vi.fn();
const tellMe = vi.fn();

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: NOW });
  window.localStorage.clear();
  at = "/home";
  person = PERSON;
  id = OWN;
  chosen = "";
  all = [{ id: OWN, name: "sam", own: true }];
  answers = { [BALANCE]: books(100), [EARNED]: earnings(), [DASHBOARD]: dashboard([mac()], [order()]), [PHONES]: phones(phone()) };
  vi.spyOn(api, "browserApi").mockReturnValue({ get: withHome(get), post, put, del } as unknown as ApiClient);
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.restoreAllMocks();
  get.mockClear();
  post.mockReset();
  put.mockReset();
  del.mockReset();
  tellMe.mockReset();
});

const passes = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));
async function open(more: Partial<HomeProps> = {}) {
  const page = render(
    <Frame me="Sam">
      <Home tellMe={tellMe} {...more} />
    </Frame>,
  );
  await passes(0);
  await passes(0);
  return page;
}
const comes = () => screen.getByRole("region", { name: "What comes in" });
const goes = () => screen.getByRole("region", { name: "What goes out" });
const plate = () => screen.getByRole("region", { name: "Balance" });
/** The cards themselves: what stands in one is a list too. */
const five = () => [...screen.getByRole("list", { name: "The five services" }).children] as HTMLElement[];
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
    expect(comes()).toHaveTextContent("so far+5.95");
    expect(comes()).toHaveTextContent("Somebody’s phone, 14 minutes so far.");
    expect(within(goes()).getByRole("link", { name: /My iPhone is open\./ })).toHaveAttribute("href", "/phones");
    expect(goes()).toHaveTextContent("−0.5 a minute");
    expect(plate()).toHaveTextContent("Two things are on.");
    expect(bar().map(text)).toEqual(["Mac earns", "178 GRID", "Phone is open"]);
    for (const word of [/provider/i, /customer/i, /switch side/i]) expect(document.body).not.toHaveTextContent(word);
  });

  it("stays the same page when it hears which balance is his, and begins anew with another one", async () => {
    const home = () => (
      <Frame me="Sam">
        <Home tellMe={tellMe} />
      </Frame>
    );
    const buy = () => within(screen.getByRole("region", { name: "Balance" })).getByRole("link", { name: "Buy" });
    id = null;
    const { rerender } = render(home());
    const before = buy();
    id = OWN;
    rerender(home());
    await passes(0);
    expect(screen.getByTestId("balance")).toHaveTextContent("178");
    expect(buy()).toBe(before);
    chosen = OWN;
    rerender(home());
    expect(buy()).not.toBe(before);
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
    expect(goes()).not.toHaveTextContent(/Use what others share|Open a phone/);
    expect(comes()).not.toHaveTextContent(/Share a computer/);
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

it("keeps the room that what comes in had the last time, until the answer is there", async () => {
  vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue(new DOMRect(0, 0, 390, 515));
  await open();
  expect(comes().style.minHeight, "now it is as high as what it says").toBe("");
  cleanup();
  answers[BALANCE] = new Promise(() => {});
  await open();
  expect(comes().style.minHeight).toBe("515px");
  cleanup();
  vi.stubGlobal("innerWidth", window.innerWidth + 1);
  await open();
  expect(comes().style.minHeight, "a window of another width has other lines").toBe("");
  vi.unstubAllGlobals();
});

it("shows whoever runs ioGrid the way to the administrator view, and nobody else", async () => {
  await open();
  expect(screen.queryByRole("region", { name: "Administrator view" })).toBeNull();
  cleanup();
  render(
    <Frame me="Sam" admin="https://admin.example.com">
      <Home tellMe={tellMe} />
    </Frame>,
  );
  await passes(0);
  expect(within(screen.getByRole("region", { name: "Administrator view" })).getByRole("link", { name: "Go in" })).toHaveAttribute("href", "https://admin.example.com");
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
  const LATE = { lastSeenAt: new Date(NOW - 20 * 60_000).toISOString() };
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
    ["too small", mac({ capabilities: { supportedWorkloadTypes: ["WORKLOAD_TYPE_BANDWIDTH"] }, hostInfo: { ...mac().hostInfo, totalMemoryMib: "4096" } }), undefined, "Mac mini is connected.", "Mac is connected"],
    ["with 8 GB", mac({ capabilities: { supportedWorkloadTypes: ["WORKLOAD_TYPE_BANDWIDTH"] }, hostInfo: { ...mac().hostInfo, totalMemoryMib: "8192" } }), undefined, "Mac mini is switched off. This Mac has 8 GB: it runs Android phones.", "Mac is off"],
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
    expect(within(comes()).getByRole("link", { name: "One of two computers earns." })).toHaveAttribute("href", "/macs");
    expect(within(comes()).getAllByRole("listitem").map(text)).toEqual(["Studio is silent", "Mac mini earns", "Add a computer Windows, Linux or Mac"]);
    expect(text(bar()[0]!)).toBe("Computers 1 of 2 earn");
    expect(within(comes()).getByRole("link", { name: "See all 2 computers" }), "the middle width shows one").toHaveAttribute("href", "/macs");
  });

  it.each([
    ["silent", LATE, ""],
    ["cannot work", {}, "Xcode is missing"],
  ])("one in trouble is never left out for those that earn: %s", async (_, more, cannot) => {
    const id = (n: number) => ({ id: { value: String(n).repeat(36) } });
    const list = [mac({ ...id(4), displayName: "One" }), mac({ ...id(5), displayName: "Two" }), mac({ ...id(6), displayName: "Studio", ...more })];
    answers[DASHBOARD] = { ...dashboard(list, [order({ provider_id: id(4).id.value }), order({ build_id: "c", provider_id: id(5).id.value })]),
      macs: { [id(4).id.value]: { cannot_build: "" }, [id(5).id.value]: { cannot_build: "" }, [id(6).id.value]: { cannot_build: cannot } } };
    await open();
    expect(within(comes()).getByRole("link", { name: "Two of three computers earn." })).toBeInTheDocument();
    const [first] = within(comes()).getAllByRole("listitem");
    expect(first).toHaveTextContent(/^Studio (is silent|not now)$/);
    expect(within(first!).getByRole("link")).toHaveAttribute("href", `/macs/${id(6).id.value}`);
    expect(within(comes()).getByRole("link", { name: "See all 3 computers" })).toHaveAttribute("href", "/macs");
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
    expect(within(goes()).getAllByRole("button").map((b) => text(b))).toEqual(["Go in My iPhone", "Open Old one"]);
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
    const others = within(within(goes()).getByRole("list", { name: "Also for me" })).getAllByRole("link");
    for (const link of within(goes()).getAllByRole("link").filter((l) => !others.includes(l))) expect(link).toHaveAttribute("href", "/phones");
  });
});

describe("whoever has nothing yet", () => {
  beforeEach(() => {
    answers = { [BALANCE]: books(0), [EARNED]: earnings(nothing), [DASHBOARD]: dashboard([]), [PHONES]: phones() };
  });

  it("is offered both, and hears what a phone costs before he has something to spend", async () => {
    await open();
    for (const half of [comes(), goes()]) expect(half, "the invitation has its full colours").toHaveClass("on");
    expect(screen.getByTestId("balance")).toHaveTextContent(/^0$/);
    expect(plate()).toHaveTextContent("Nothing yet.");
    expect(within(goes()).getByRole("link", { name: "See what one costs" })).toHaveAttribute("href", "/phones");
    expect(within(comes()).getByRole("link", { name: "Add a computer" })).toHaveAttribute("href", "/macs/new");
    const kinds = within(within(comes()).getByRole("list", { name: "Computers you can share" })).getAllByRole("link");
    expect(kinds.map((l) => [text(l), l.getAttribute("href")])).toEqual([
      ["Windows work is coming", "/macs/new/get?system=win"], ["Linux work is coming", "/macs/new/get?system=linux"], ["Mac earns today", "/macs/new/mac"],
    ]);
    expect(comes()).toHaveTextContent("A Mac earns with an Apple chip, from 8 GB on.");
    expect(bar().map(text)).toEqual(["Computers none yet", "0 GRID", "Phones none yet"]);
  });

  describe("has one bright button on the whole page", () => {
    /** What his browser says of itself. */
    const at = (userAgent: string, platform = "", maxTouchPoints = 0) => {
      for (const [name, value] of Object.entries({ userAgent, platform, maxTouchPoints })) Object.defineProperty(window.navigator, name, { value, configurable: true });
    };
    afterEach(() => {
      for (const name of ["userAgent", "platform", "maxTouchPoints"]) Reflect.deleteProperty(window.navigator, name);
    });
    const bright = () => [...screen.getByRole("main").querySelectorAll(".btn:not(.line)")].map((b) => [text(b), b.getAttribute("href")]);
    const MAC_OS = ["Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)", "MacIntel"] as const;
    const WINDOWS = ["Mozilla/5.0 (Windows NT 10.0; Win64; x64)", "Win32"] as const;
    const FREE = "Nothing yet. The VPN needs none: 2 GB a month are free.";
    const LOOK = "Nothing yet. A phone in this browser is the first thing to try.";
    const VPN_STEP = ["Get the VPN", "/vpn"];
    const PHONES_STEP = ["See the phones", "/phones"];

    it.each([
      ["a Mac", MAC_OS, { mac: true, windows: false, android: false }, VPN_STEP, FREE],
      ["a Mac without a package for it", MAC_OS, { mac: false, windows: true, android: false }, PHONES_STEP, LOOK],
      ["Linux", ["Mozilla/5.0 (X11; Linux x86_64)", "Linux x86_64"], { mac: false, windows: false, android: false }, VPN_STEP, FREE],
      ["Windows", WINDOWS, { mac: false, windows: true, android: false }, VPN_STEP, FREE],
      ["Windows without a package for it", WINDOWS, { mac: true, windows: false, android: false }, PHONES_STEP, LOOK],
      ["an iPhone", ["Mozilla/5.0 (iPhone; CPU iPhone OS 26_0 like Mac OS X)", "iPhone", 5], { mac: true, windows: true, android: false }, ["Get the VPN", "/ask?for=vpn"], FREE],
      ["an iPad", [...MAC_OS, 5], { mac: true, windows: true, android: false }, PHONES_STEP, LOOK],
      ["Android", ["Mozilla/5.0 (Linux; Android 16; Pixel 9)", "Linux armv81", 5], { mac: false, windows: false, android: true }, VPN_STEP, FREE],
      ["Android without an app for it", ["Mozilla/5.0 (Linux; Android 16; Pixel 9)", "Linux armv81", 5], { mac: true, windows: true, android: false }, PHONES_STEP, LOOK],
    ] as [string, [string, string?, number?], HomeProps["packages"], string[], string][])("that works there without any GRID: %s", async (_, browser, packages, step, says) => {
      at(...browser);
      await open({ packages });
      expect(bright()).toEqual([step]);
      expect(plate()).toHaveTextContent(says);
      expect(within(plate()).getByRole("link", { name: "Buy" })).toHaveAttribute("href", "/balance/buy");
      expect(within(plate()).queryByRole("link", { name: "Send" }), "there is nothing to send").toBeNull();
      expect(text(screen.getByRole("main")).match(/first thing/g) ?? [], "one first thing, not two").toHaveLength(step === PHONES_STEP ? 1 : 0);
    });

    it("before the phones have answered, too", async () => {
      at(...MAC_OS);
      delete answers[PHONES];
      await open({ packages: { mac: true, windows: false, android: false } });
      expect(bright()).toEqual([VPN_STEP]);
    });

    it("but not any more once something came in, also when all of it is used", async () => {
      at(...MAC_OS);
      answers[BALANCE] = books(0, { lines: [{ id: 1, at: "2026-12-26T12:51:00Z", kind: "topup", amount: grid(5), test: true }] });
      await open({ packages: { mac: true, windows: false, android: false } });
      expect(within(plate()).getAllByRole("link").map(text)).toEqual(["0", "Buy"]);
      expect(within(plate()).getByRole("link", { name: "Buy" })).not.toHaveClass("line");
      expect(plate()).toHaveTextContent("Nothing left right now. It grows when I share, and I use it here.");
    });

    it("and nothing is offered where the account is stopped", async () => {
      at(...MAC_OS);
      answers[BALANCE] = books(0, { frozen: true });
      await open({ packages: { mac: true, windows: false, android: false } });
      expect(bright()).toEqual([]);
      expect(plate()).toHaveTextContent("Your GRID cannot be used right now.");
    });
  });

  it("opens one with what he has as soon as there is something", async () => {
    answers[BALANCE] = books(25);
    answers[DASHBOARD] = dashboard([mac()]);
    await open();
    expect(within(goes()).getByRole("link", { name: "Open a phone" })).toHaveAttribute("href", "/phones");
    cleanup();
    answers[BALANCE] = books(0);
    await open();
    expect(within(goes()).getByRole("link", { name: "See what one costs" })).toHaveAttribute("href", "/phones");
  });
});

describe("the five services", () => {
  const EMPTY = { [BALANCE]: books(0), [EARNED]: earnings(nothing), [DASHBOARD]: dashboard([]), [PHONES]: phones() };
  const services = () => five().map((li) => text(within(li).getAllByRole("link")[0]!));

  it("are the same lines for everybody, and what does not run says so without a price or a day", async () => {
    const same = [
      "Phones An iPhone or Android in my browser", "App builds My code becomes a finished app", "Computers Coming A website, a bot, my AI assistant",
      "AI models Coming Answers, pictures, speech", "VPN Online from another country",
    ];
    for (const one of [answers, EMPTY, {}]) {
      answers = one as typeof answers;
      await open();
      expect(services()).toEqual(same);
      for (const li of five().slice(2, 4)) {
        expect(li).not.toHaveTextContent(/GRID|\d|\$|soon|week|month|buy/i);
        expect(within(li).getByRole("button", { name: /^Tell me when/ })).toBeEnabled();
      }
      cleanup();
    }
  });

  it("lead to the one next step", async () => {
    answers = EMPTY as typeof answers;
    await open();
    expect(five().slice(0, 2).map((li) => within(li).getAllByRole("link").map((l) => l.getAttribute("href")))).toEqual([["/phones", "/phones/new"], ["/builds", "/builds"]]);
    expect(five().slice(2, 4).map((li) => within(li).getByRole("link").getAttribute("href"))).toEqual(["/soon/box", "/soon/gpu"]);
    expect(within(five()[4]!).getAllByRole("link").map((l) => l.getAttribute("href"))).toEqual(["/vpn", "/vpn"]);
    cleanup();
    answers = { ...EMPTY, [PHONES]: phones(phone()) } as typeof answers;
    await open();
    expect(within(five()[0]!).getByRole("link", { name: "My phones" })).toHaveAttribute("href", "/phones");
  });

  describe("say of a paid month of the VPN until when it lasts, and lead to it", () => {
    const CODE = "0123456789ABCDEFGHJK";
    const keep = (more: object, whose = PERSON) => window.localStorage.setItem(monthPlace(whose, OWN), JSON.stringify({ code: CODE, kept: true, paid: 1, ...more }));
    const vpn = () => five()[4]!;
    const leads = () => within(vpn()).getAllByRole("link").slice(1).map((l) => [text(l), l.getAttribute("href")]);
    beforeEach(() => {
      vi.setSystemTime(new Date(2027, 0, 2, 12));
      answers = EMPTY as typeof answers;
    });

    it("whoever has paid it in this browser", async () => {
      keep({ until: new Date(2027, 0, 31, 9).getTime() });
      await open();
      expect(within(vpn()).getByText("My month is paid, at least until 31 January")).toHaveClass("on");
      expect(leads()).toEqual([["My month", "/balance/vpn"], ["See the VPN", "/vpn"]]);
      // The code is as good as money, and this page is often open.
      expect(document.body.innerHTML).not.toMatch(/0123456789ABCDEFGHJK|0123-4567/);
    });

    it("whoever has paid it in another browser", async () => {
      answers = { ...EMPTY, [BALANCE]: books(40, { lines: [{ id: 2, at: new Date(2027, 0, 1, 9).toISOString(), kind: "vpn", amount: `-${grid(60)}` }] }) } as typeof answers;
      await open();
      expect(vpn()).toHaveTextContent("A month is paid, at least until 31 January. Its code is in the browser that paid it");
      expect(leads()[0]).toEqual(["My month", "/balance/vpn"]);
    });

    it("whose month may be over, and nobody else", async () => {
      keep({ until: new Date(2026, 11, 30).getTime() });
      await open();
      expect(vpn()).toHaveTextContent("My month may be over");
      cleanup();
      window.localStorage.clear();
      keep({ until: new Date(2027, 0, 31).getTime() }, "44444444-4444-4444-8444-444444444444");
      await open();
      expect(vpn()).not.toHaveTextContent(/month/);
      expect(leads()).toEqual([["See the VPN", "/vpn"]]);
    });
  });

  it("lead to my own home once that way of the VPN is open, and until then to the app", async () => {
    answers = { ...EMPTY, [VPN]: { on: false } } as typeof answers;
    await open();
    expect(five()[4]).toHaveTextContent("Shares its internet is coming");
    expect(within(five()[4]!).getByRole("link", { name: "See the VPN" })).toHaveAttribute("href", "/vpn");
    cleanup();
    answers[VPN] = { on: true };
    await open();
    expect(services()[4]).toBe("VPN My iPhone, through my own home");
    expect(five()[4]).toHaveClass("runs");
    expect(five()[4]).toHaveTextContent("Lets my iPhone out only if I say yes");
    expect(within(five()[4]!).getAllByRole("link").map((l) => l.getAttribute("href"))).toEqual(["/use/vpn", "/use/vpn"]);
    expect(within(five()[4]!).getByRole("link", { name: "Add a device" })).toBeInTheDocument();
    expect(within(five()[4]!).queryByRole("button")).toBeNull();
    // What opens there says nothing of the others.
    expect(services().slice(2, 4).every((s) => s.includes("Coming"))).toBe(true);
  });

  it("say what of somebody else runs on my Mac now, and never my own", async () => {
    await open();
    expect(five()[0]).toHaveTextContent("Runs a phone one now, on Mac mini");
    expect(five()[1]).toHaveTextContent("Builds an app on a Mac");
    cleanup();
    answers[DASHBOARD] = dashboard([mac()], [order({ phone: false }), order({ build_id: "c", own: true })]);
    await open();
    expect(five()[0]).toHaveTextContent("Runs a phone on a Mac");
    expect(five()[1]).toHaveTextContent("Builds an app one now, on Mac mini");
  });

  it("write a wish down with one press, once", async () => {
    let answer: (told: object) => void = () => {};
    tellMe.mockImplementation(() => new Promise((ok) => (answer = ok)));
    answers[WISHES] = { wishes: [] };
    await open();
    fireEvent.click(within(five()[2]!).getByRole("button", { name: "Tell me when computers open" }));
    fireEvent.click(within(five()[2]!).getByRole("button"));
    expect(tellMe).toHaveBeenCalledTimes(1);
    expect(Object.fromEntries(tellMe.mock.calls[0]![0] as FormData)).toEqual({ what: "box" });
    await act(async () => answer({ mail: "sam@example.com", at: 1 }));
    expect(five()[2]).toHaveTextContent("We write to you");
    expect(screen.getAllByRole("status").map((s) => s.textContent)).toContain("One mail to sam@example.com on the day it opens. Nothing else.");
    expect(within(five()[3]!).getByRole("button", { name: /^Tell me when/ })).toBeEnabled();
  });

  it("show what I wait for on each of my devices, as ioGrid has it, and nothing before it is known", async () => {
    let known: (wishes: object) => void = () => {};
    answers[WISHES] = new Promise((ok) => (known = ok));
    await open();
    for (const li of five().slice(2, 4)) expect(within(li).queryByRole("button")).toBeNull();
    await act(async () => known({ wishes: ["gpu"] }));
    expect(five()[3]).toHaveTextContent("We write to you");
    expect(within(five()[2]!).getByRole("button")).toHaveAccessibleName("Tell me when computers open");
  });

  it("take a wish back with one press, and say so when it was not taken back", async () => {
    answers[WISHES] = { wishes: ["box", "gpu"] };
    await open();
    const button = () => within(five()[2]!).getByRole("button");
    const says = () => screen.getAllByRole("status").map((s) => s.textContent).join(" ");
    expect(button()).toHaveAccessibleName("Do not write to me computers open");
    del.mockRejectedValueOnce(new ApiError(503, "unavailable", "")).mockResolvedValueOnce(undefined);
    fireEvent.click(button());
    await passes(0);
    expect(says()).toContain("This does not work just now. Try it again in a minute.");
    expect(five()[2]).toHaveTextContent("We write to you");
    button().focus();
    fireEvent.click(button());
    await passes(0);
    expect(del.mock.calls).toEqual([["/api/v1/me/wishes/box"], ["/api/v1/me/wishes/box"]]);
    expect(says()).toContain("No mail when computers open.");
    expect(five()[2]).not.toHaveTextContent("We write to you");
    expect(button()).toHaveAccessibleName("Tell me when computers open");
    expect(button(), "whoever is there with the keyboard stays there").toHaveFocus();
    expect(five()[3], "the other one stays").toHaveTextContent("We write to you");
    expect(tellMe).not.toHaveBeenCalled();
  });

  it("say why a wish was not written down, and can be asked again", async () => {
    for (const told of [async () => ({ problem: "Try it again in a minute.", at: 1 }), async () => Promise.reject(new Error("offline"))]) {
      tellMe.mockImplementationOnce(told);
      await open();
      fireEvent.click(within(five()[3]!).getByRole("button"));
      await passes(0);
      expect(screen.getAllByRole("status").map((s) => s.textContent).join(" ")).toContain("Try it again in a minute.");
      expect(within(five()[3]!).getByRole("button", { name: "Tell me when AI models open" })).toBeEnabled();
      cleanup();
    }
  });
});

describe("the two halves", () => {
  it("of whoever only uses, only shares, or has a PC that no work is there for", async () => {
    answers = { [BALANCE]: books(96.5), [EARNED]: earnings(nothing), [DASHBOARD]: dashboard([]), [PHONES]: phones(phone()) };
    await open();
    expect(comes()).toHaveTextContent("Share a computer.");
    expect(comes(), "he has things, and nothing earns").not.toHaveClass("on");
    expect(plate()).toHaveTextContent(/All of it bought(?! or given)/);
    expect(within(goes()).getByRole("button", { name: "Go in My iPhone" })).toBeEnabled();
    cleanup();
    answers = { [BALANCE]: books(0), [EARNED]: earnings(), [DASHBOARD]: dashboard([mac()], [order()]), [PHONES]: phones() };
    await open();
    expect(comes()).toHaveTextContent("Mac mini is earning.");
    expect(goes()).toHaveTextContent("Use what others share.");
    const all = within(goes()).getByRole("list", { name: "What I can use" });
    expect(within(all).getAllByRole("link").map(text)).toEqual(["VPN", "Phones", "App builds", "Computers Coming", "AI models Coming"]);
    expect(within(all).getByRole("link", { name: "VPN" })).toHaveAttribute("href", "/vpn");
    cleanup();
    const pc = mac({ displayName: "Gaming PC", hostInfo: { ...mac().hostInfo, platform: "PLATFORM_WINDOWS", osVersion: "Windows 11" }, capabilities: { supportedWorkloadTypes: ["WORKLOAD_TYPE_BANDWIDTH"] } });
    answers[DASHBOARD] = dashboard([pc], [], undefined);
    await open();
    expect(within(comes()).getAllByRole("link", { name: /Gaming PC/ })).toHaveLength(2);
    expect(comes()).not.toHaveTextContent(/earn(s|ing)\b/);
  });

  it("show two phones at the most, and lead to all of them", async () => {
    const paused = (n: number) => phone({ id: String(n).repeat(32), name: `Phone ${n}`, state: "paused", opening: undefined });
    answers[PHONES] = phones(paused(1), paused(2), paused(3));
    await open();
    expect(goes()).toHaveTextContent("My phones are paused.");
    expect(within(within(goes()).getByRole("list", { name: "My phones" })).getAllByRole("listitem")).toHaveLength(2);
    expect(within(goes()).getByRole("link", { name: "All 3 phones" })).toHaveAttribute("href", "/phones");
    cleanup();
    answers[PHONES] = phones(phone(), paused(2), paused(3));
    await open();
    expect(within(goes()).getByRole("link", { name: "All 3 phones" })).toHaveAttribute("href", "/phones");
    expect(within(goes()).getByRole("button", { name: "Pause My iPhone" })).toBeEnabled();
  });

  it("say what all open phones cost in this minute, and never that an open one is paused", async () => {
    const two = (more: object) => phones(phone(), phone({ id: "b".repeat(32), name: "My Android", platform: "android", ...more }));
    const cost = phone().cost;
    for (const [has, says] of [
      [phones(phone()), "−0.5 a minuteFor 6 more minutes, then 0.01."],
      [phones(phone({ cost: { ...cost, first_minutes_left: 1 } })), "−0.5 a minuteFor 1 more minute, then 0.01."],
      [two({}), "−1 a minuteBoth together."],
      [two({ cost: { ...cost, first_minutes_left: 0 } }), "−0.51 a minuteBoth together."],
      [two({ cost: { ...cost, free: true } }), "−0.5 a minuteBoth together."],
      [two({ cost: undefined }), ""],
      [phones(phone({ cost: { ...cost, free: true } })), "It runs on your own Mac, so its minutes cost nothing."],
      [phones(phone({ state: "saving", opening: undefined })), ""],
      [phones(phone({ state: "paused", opening: undefined })), "Paused, its minutes cost nothing."],
    ] as const) {
      answers[PHONES] = has;
      await open();
      expect(text(goes().querySelector(".says > div")!)).toBe(says);
      cleanup();
    }
  });

  it("have what this month has added, and never more than the middle calls earned", async () => {
    vi.setSystemTime(new Date("2026-12-27T10:00:00Z"));
    const day = (id: number, at: string, n: number) => ({ id, at, kind: "earned", amount: grid(n), builds: 0, phones: 1 });
    answers[DASHBOARD] = dashboard([mac({ lastSeenAt: new Date().toISOString() })]);
    answers[BALANCE] = books(178, { lines: [day(3, "2026-12-27T00:00:00Z", 4.25), day(2, "2026-12-03T00:00:00Z", 10), day(1, "2026-11-30T00:00:00Z", 99)] });
    await open();
    expect(text(comes())).toContain("added in December+14.25");
    expect(comes()).not.toHaveTextContent(/so far|today/);
    cleanup();
    answers[EARNED] = earnings({ in_balance: grid(3), payable: sum(0, 0), waiting: sum(0, 0) });
    await open();
    expect(plate()).toHaveTextContent("175 bought + 3 earned");
    expect(comes()).not.toHaveTextContent("added in");
  });

  it("never call bought what may be a present older than the books show", async () => {
    answers[EARNED] = earnings(nothing);
    answers[BALANCE] = books(100, { lines: Array.from({ length: 50 }, (_, i) => ({ id: i + 1, at: "2026-12-26T12:51:00Z", kind: "close", amount: `-${grid(1)}` })) });
    await open();
    expect(plate()).toHaveTextContent("All of it bought or given");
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
