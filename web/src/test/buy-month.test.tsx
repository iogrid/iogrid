/**
 * Buying a month of the VPN on /balance/vpn. Money and code never come apart: the code is kept before it is paid, and a
 * second press, a closed window, a lost answer or another tab stay one month whose code the buyer has.
 */
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { BuyMonth } from "@/components/balance/month";
import * as api from "@/lib/api";
import { ApiError, type ApiClient } from "@/lib/api";
import { grouped, monthPlace, paidWith, readMonth } from "@/lib/month";
import type { Here } from "@/lib/vpn";
import { WalletProvider } from "@/lib/wallet";
import { withHome } from "./home-answer";

const OWN = "22222222-2222-4222-8222-222222222222";
const TEAM = "33333333-3333-4333-8333-333333333333";
const PERSON = "11111111-1111-4111-8111-111111111111";
const PLACE = monthPlace(PERSON, OWN);
const CODE = "0123456789ABCDEFGHJK";
const GRID = 1_000_000_000n;
const MONTHS = "/api/v1/customer/billing/vpn-months";

let own = true;
let workspace = OWN;
vi.mock("@/lib/use-workspace", () => ({
  useWorkspace: () => ({
    id: workspace,
    error: null,
    all: [
      { id: OWN, name: "sam", own },
      { id: TEAM, name: "Film club", own: false },
    ],
  }),
  useWorkspaceLink: () => (path: string) => path,
}));
vi.mock("next/navigation", () => ({ useSearchParams: () => new URLSearchParams(), usePathname: () => "/balance/vpn" }));
const signedOut = vi.fn();
vi.mock("@/lib/signed-out", () => ({ signedOut: () => signedOut() }));

/** What our service knows: the balance, and the fingerprints that are paid. */
let has = 100n * GRID;
let paid = new Set<string>();
let price: string | undefined = String(60n * GRID);
let frozen = false;
let sells = true;
/** What has gone in and out of the balance. */
let lines: object[] = [];
/** So many questions whether a month is paid get no answer. */
let silences = 0;
/** As many more after an answer that was lost. */
let quiet = 0;
/** What our service says to each question instead. */
let refuses: ApiError | null = null;
/** What another tab does while our service thinks about a question. */
let meanwhile: (() => void) | null = null;
/** Until then no payment gets its answer. */
let holds: Promise<void> | null = null;
/** What happens to the next call to buy instead: the service has done it, and the answer is lost; or it never arrives there. */
let fate: ("answer lost" | "never arrives" | ApiError)[] = [];
const sent = vi.fn();
const copied = vi.fn();

const post = async (path: string, body: { workspace_id: string; paid: string; most?: string }) => {
  sent(path, body);
  if (path === `${MONTHS}/paid`) {
    meanwhile?.();
    if (refuses) throw refuses;
    if (silences-- > 0) throw new ApiError(503, "unavailable", "no answer");
    return { paid: paid.has(body.paid) };
  }
  const next = fate.shift();
  if (next === "never arrives") throw new TypeError("Failed to fetch");
  if (next instanceof ApiError) throw next;
  if (!paid.has(body.paid)) {
    const costs = price === "0" ? 0n : 60n * GRID;
    if (has < costs) throw new ApiError(402, "insufficient_credit", "not enough");
    has -= costs;
    paid.add(body.paid);
  }
  if (holds) await holds;
  if (next === "answer lost") {
    silences = quiet;
    throw new ApiError(503, "unavailable", "no answer");
  }
  return { cost: String(60n * GRID) };
};
const bought = () => sent.mock.calls.filter(([path]) => path === MONTHS).map(([, body]) => body);

beforeEach(() => {
  meanwhile = null;
  [own, has, paid, price, frozen, sells, fate, silences] = [true, 100n * GRID, new Set(), String(60n * GRID), false, true, [], 0];
  [workspace, quiet, refuses, holds, lines] = [OWN, 0, null, null, []];
  window.localStorage.clear();
  Object.assign(navigator, { clipboard: { writeText: copied } });
  copied.mockResolvedValue(undefined);
  const get = async (path: string) => {
    if (path.includes("/provide/dashboard")) return { has_provider: false };
    if (path.includes("/customer/credit")) throw new ApiError(503, "unavailable", "no answer");
    if (path.includes("/customer/phones")) return { phones: [], platforms: [] };
    if (path.includes("/earnings")) throw new ApiError(503, "unavailable", "no answer");
    if (path.includes("/billing/balance"))
      return { available: String(has), reserved: "0", frozen, price_per_minute: String(GRID / 2n), low: false, lines };
    return {
      ...{ sells, broken: false, test: false, label: "x", unit: String(GRID), unit_price: 8, currency: "USD" },
      ...{ unit_minutes: 2, min_units: 10, max_units: 1000, topups: [], ...(price && { vpn_month: price }) },
    };
  };
  vi.spyOn(api, "browserApi").mockReturnValue({ get: withHome(get), post } as unknown as ApiClient);
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.restoreAllMocks();
  for (const f of [sent, copied, signedOut]) f.mockReset();
});

const open = (mac = false, person = PERSON, device: Here | null = null, windows = false, sign = false, android = false) =>
  render(
    <WalletProvider>
      <BuyMonth person={person} open={{ mac, windows, android, sign }} device={device} />
    </WalletProvider>,
  );
const press = async (name: string | RegExp) => fireEvent.click(await screen.findByRole("button", { name }));
const heading = (name: string) => screen.findByRole("heading", { level: 1, name });
const noPay = () => expect(screen.queryByRole("button", { name: /^Pay/ })).toBeNull();
/** A button that has just come takes no press in its first moment. */
const settled = () => waitFor(() => expect(screen.getByRole("button", { name: /^Pay/ }).closest("[aria-disabled]")).toBeNull());
/** The heading is there before the price, the balance and the count of months have come: what hangs on them is waited for. */
const reads = (words: string) => waitFor(() => expect(screen.getByTestId("vpn-month")).toHaveTextContent(words));
/** Where it says that a month works, in its order. */
const places = () => within(screen.getByTestId("today")).getAllByRole("listitem").map((li) => li.querySelector("b")!.textContent);
const keep = (month: object) => window.localStorage.setItem(PLACE, JSON.stringify(month));

describe("a month of the VPN on the website", () => {
  it("shows the code, pays only when it is kept, and says what to do with it", async () => {
    open(true);
    await heading("A month of the VPN");
    await reads("Five devices at the same time");
    await reads("It does not renew itself");
    await reads("It comes from your balance. Then you have 40 GRID.");
    await press("Get my code");

    await heading("Keep this code.");
    const { code, kept } = readMonth(PLACE)!;
    expect(kept).toBe(false);
    expect(screen.getByTestId("month-code")).toHaveTextContent(grouped(code));
    noPay();
    await press("Copy the code");
    await settled();
    expect(copied).toHaveBeenCalledWith(grouped(code));
    expect(sent).not.toHaveBeenCalled();

    await press("Pay 60 GRID");
    await heading("Your month is paid.");
    const first = await paidWith(code, 1);
    expect(bought()).toEqual([{ workspace_id: OWN, paid: first, most: String(60n * GRID) }]);
    expect([...paid]).toEqual([first]);
    expect(readMonth(PLACE)).toMatchObject({ code, kept: true, paid: 1, sent: undefined });
    expect(screen.getByTestId("month-code")).toHaveTextContent(grouped(code));
    expect(screen.getByRole("img", { name: /QR code/ })).toBeInTheDocument();
    for (const [title, way, href] of [
      ["Mac", "Get the app for the Mac", "/vpn#mac"],
      ["Linux", "Get the command for Linux", "/vpn?on=linux#linux"],
      ["iPhone", "Ask for the app for the iPhone", "/ask?for=vpn"],
    ]) {
      expect(screen.getByText(title!)).toBeInTheDocument();
      expect(screen.getByRole("link", { name: way })).toHaveAttribute("href", href);
    }
    for (const name of [/Windows/, /Android/]) expect(document.body).not.toHaveTextContent(name);
  });

  it("gives a month for nothing to whoever shares their internet, also with an empty balance", async () => {
    [price, has] = ["0", 0n];
    keep({ code: CODE, kept: true, paid: 0 });
    open();
    expect(await screen.findByText("You share your internet, so this month costs you nothing.")).toBeInTheDocument();
    await press("Pay 0 GRID");
    await heading("Your month is paid.");
    expect(bought()).toEqual([{ workspace_id: OWN, paid: await paidWith(CODE, 1), most: "0" }]);
  });

  it("never sends the code, nor what a device opens a month with", async () => {
    open();
    await press("Get my code");
    await press("Save as a file");
    await press("The file is there");
    await settled();
    await press("Pay 60 GRID");
    await heading("Your month is paid.");
    const { code } = readMonth(PLACE)!;
    const said = JSON.stringify(sent.mock.calls);
    expect(said).not.toContain(code);
    expect(said).not.toContain(grouped(code));
    for (const [, body] of sent.mock.calls) expect(Object.keys(body).filter((k) => !["workspace_id", "paid", "most"].includes(k))).toEqual([]);
    expect(window.location.href).not.toContain(code);
  });

  it("names no Mac while nobody can get the VPN for it", async () => {
    keep({ code: CODE, kept: true, paid: 1 });
    open();
    await heading("Your month is paid.");
    expect(await screen.findByText("Linux")).toBeInTheDocument();
    expect(screen.queryByText("Mac")).toBeNull();
  });

  it("takes a second press of the button that showed the code for nothing", async () => {
    open();
    await press("Get my code");
    await press("I wrote it down");
    fireEvent.click(screen.getByRole("button", { name: "Pay 60 GRID" }));
    await settled();
    expect(bought()).toHaveLength(0);
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Keep this code.");
    await press("Pay 60 GRID");
    await heading("Your month is paid.");
    expect(bought()).toHaveLength(1);
  });

  it("stays one month when somebody presses twice", async () => {
    keep({ code: CODE, kept: true, paid: 0 });
    open();
    const pay = await screen.findByRole("button", { name: "Pay 60 GRID" });
    fireEvent.click(pay);
    fireEvent.click(pay);
    await heading("Your month is paid.");
    expect(bought()).toHaveLength(1);
    expect(has).toBe(40n * GRID);
  });

  it("finds by itself that it is paid when the answer is lost", async () => {
    keep({ code: CODE, kept: true, paid: 0 });
    fate = ["answer lost"];
    open();
    await press("Pay 60 GRID");
    await heading("Your month is paid.");
    expect(bought()).toHaveLength(1);
    expect(has).toBe(40n * GRID);
  });

  it("says that a month is paid already, and takes nothing for it", async () => {
    keep({ code: CODE, kept: true, paid: 0 });
    open();
    await screen.findByRole("button", { name: "Pay 60 GRID" });
    paid.add(await paidWith(CODE, 1)); // in another browser
    await press("Pay 60 GRID");
    await heading("Your month is paid.");
    expect(screen.getByText(/Nothing was taken a second time/)).toBeInTheDocument();
    expect(bought()).toHaveLength(0);
  });

  it("finds a paid month again after the window was closed before the answer", async () => {
    keep({ code: CODE, kept: true, paid: 0 });
    paid.add(await paidWith(CODE, 1));
    open();
    await heading("Your month is paid.");
    expect(screen.getByTestId("month-code")).toHaveTextContent(grouped(CODE));
    expect(readMonth(PLACE)?.paid).toBe(1);
    expect(bought()).toHaveLength(0);
  });

  it("goes on with the code that it has shown after the window was closed", async () => {
    keep({ code: CODE, kept: false, paid: 0 });
    open();
    await heading("Keep this code.");
    expect(screen.getByTestId("month-code")).toHaveTextContent(grouped(CODE));
    noPay();
  });

  it("shows the code and the month also when our service does not answer", async () => {
    keep({ code: CODE, kept: true, paid: 2 });
    vi.mocked(api.browserApi).mockReturnValue({
      get: () => Promise.reject(new ApiError(503, "unavailable", "no answer")),
      post: () => Promise.reject(new ApiError(503, "unavailable", "no answer")),
    } as unknown as ApiClient);
    open();
    await heading("Your month is paid.");
    expect(screen.getByTestId("months")).toHaveTextContent("2 months are paid");
  });

  it("says nothing about a code before it knows whether it is paid", async () => {
    keep({ code: CODE, kept: true, paid: 0 });
    paid.add(await paidWith(CODE, 1));
    has = 40n * GRID;
    silences = 1;
    open();
    await waitFor(() => expect(sent).toHaveBeenCalledTimes(1));
    expect(await screen.findByText("We do not know yet whether this code is paid.")).toBeInTheDocument();
    expect(document.body).not.toHaveTextContent(/GRID for 30 days|to your payment|not paid yet/);
    await heading("Your month is paid.");
    await reads("It costs 60 GRID, and you have 40 to use.");
    expect(bought()).toHaveLength(0);
  });

  it("shows a code that is there also when it cannot be paid now", async () => {
    keep({ code: CODE, kept: true, paid: 0 });
    has = 40n * GRID;
    const first = open();
    await heading("Your code is not paid yet.");
    expect(screen.getByTestId("month-code")).toHaveTextContent(grouped(CODE));
    expect(await screen.findByRole("link", { name: "Buy GRID" })).toHaveAttribute("href", "/balance/buy?units=20");
    noPay();
    first.unmount();
    price = undefined;
    open();
    await heading("Your code is not paid yet.");
    expect(screen.getByTestId("month-code")).toHaveTextContent(grouped(CODE));
  });

  it("closes the question about a month that was paid in another tab", async () => {
    has = 200n * GRID;
    for (const n of [1, 2]) paid.add(await paidWith(CODE, n));
    keep({ code: CODE, kept: true, paid: 2 });
    open();
    await press("Add a month");
    expect(screen.getByRole("dialog")).toBeInTheDocument();
    paid.add(await paidWith(CODE, 3));
    keep({ code: CODE, kept: true, paid: 3 });
    act(() => void window.dispatchEvent(new StorageEvent("storage", { key: PLACE })));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(screen.getByTestId("months")).toHaveTextContent("3 months are paid");
  });

  it("follows another tab, and never writes over its code", async () => {
    open();
    await heading("A month of the VPN");
    await screen.findByRole("button", { name: "Get my code" });
    keep({ code: CODE, kept: false, paid: 0 });
    await press("Get my code");
    expect(await screen.findByTestId("month-code")).toHaveTextContent(grouped(CODE));

    // There it is paid too.
    paid.add(await paidWith(CODE, 1));
    keep({ code: CODE, kept: true, paid: 1 });
    act(() => void window.dispatchEvent(new StorageEvent("storage", { key: PLACE })));
    await heading("Your month is paid.");
  });

  it("asks before one month more, takes the same code, and a second press of it pays nothing", async () => {
    has = 200n * GRID;
    keep({ code: CODE, kept: true, paid: 1 });
    paid.add(await paidWith(CODE, 1));
    open();
    await heading("Your month is paid.");
    await press("Add a month");
    const sheet = screen.getByRole("dialog", { name: "Pay 60 GRID for one month more?" });
    await waitFor(() => expect(sheet).toHaveTextContent("You have 200 GRID, and then 140."));
    const pay = within(sheet).getByRole("button", { name: "Pay 60 GRID" });
    fireEvent.click(pay); // the second press of "Add a month"
    expect(bought()).toHaveLength(0);
    await settled();
    fireEvent.click(pay);
    fireEvent.click(pay);
    expect(await screen.findByText("One month more is paid.")).toBeInTheDocument();
    expect(screen.getByTestId("months")).toHaveTextContent("2 months are paid with this code");
    expect(bought()).toEqual([{ workspace_id: OWN, paid: await paidWith(CODE, 2), most: String(60n * GRID) }]);
    expect(has).toBe(140n * GRID);
    expect(readMonth(PLACE)).toMatchObject({ code: CODE, kept: true, paid: 2, sent: undefined });
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("makes a month from the app longer, and takes only a code with which one is paid", async () => {
    for (const n of [1, 2]) paid.add(await paidWith(CODE, n));
    open();
    await press("I have a code already");
    await heading("Which code do you have?");
    const field = screen.getByLabelText("The code of your month");
    for (const [text, says] of [
      ["0123", /20 letters/],
      ["ZZZZ-ZZZZ-ZZZZ-ZZZZ-ZZZZ", /No month is paid with this code/],
    ] as const) {
      fireEvent.change(field, { target: { value: text } });
      await press("Use this code");
      expect(await screen.findByText(says)).toBeInTheDocument();
      expect(readMonth(PLACE)).toBeNull();
    }
    fireEvent.change(field, { target: { value: grouped(CODE).toLowerCase() } });
    await press("Use this code");
    await heading("Your month is paid.");
    expect(readMonth(PLACE)).toMatchObject({ code: CODE, kept: true, paid: 2 });
    expect(bought()).toHaveLength(0);
  });

  it.each([
    ["enough for another one", 100n],
    ["too few for another one", 40n],
  ])("says to whoever has paid it in another browser where its code is, before he pays again: %s", async (_, left) => {
    has = left * GRID;
    lines = [{ id: 2, at: new Date(Date.now() - 86_400_000).toISOString(), kind: "vpn", amount: String(-60n * GRID) }];
    open();
    expect(await screen.findByTestId("elsewhere")).toHaveTextContent(
      "A month is paid from your balance already. Its code is in the browser that paid it. Open this page there, or enter the code here.",
    );
    const [holds, gets] = ["I have a code already", "Get my code"].map((name) => screen.queryByRole("button", { name }));
    if (left >= 60n) {
      expect(gets!.nextElementSibling, "beside each other").toBe(holds);
      expect(holds!.className, "and with the same weight").toBe(gets!.className);
    } else expect(gets).toBeNull();
    await press("I have a code already");
    await heading("Which code do you have?");
  });

  it("leads to more GRID when they are not enough", async () => {
    has = 12n * GRID + 1n;
    open();
    expect(await screen.findByText("A month costs 60 GRID, and you have 12 to use.")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Buy GRID" })).toHaveAttribute("href", "/balance/buy?units=48");
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("says why nothing was paid, and looks at the price again", async () => {
    keep({ code: CODE, kept: true, paid: 0 });
    for (const [code, status, says] of [
      ["insufficient_credit", 402, /not enough/],
      ["account_frozen", 403, /cannot be used right now/],
      ["owner_or_admin_only", 403, /Only whoever looks after this balance/],
      ["other_content", 409, /from another balance/],
      ["price_changed", 409, /another price now/],
    ] as const) {
      fate.push(new ApiError(status, code, "x"));
      if (code === "price_changed") price = String(70n * GRID);
      if (screen.queryByRole("heading") === null) open();
      await screen.findByRole("button", { name: "Pay 60 GRID" });
      await settled();
      await press("Pay 60 GRID");
      expect(await screen.findByText(says)).toBeInTheDocument();
    }
    expect(await screen.findByRole("button", { name: "Pay 70 GRID" })).toBeInTheDocument();
    expect(has).toBe(100n * GRID);
  });

  it("brings whoever is signed out back to this page", async () => {
    keep({ code: CODE, kept: true, paid: 0 });
    fate = [new ApiError(401, "unauthorized", "x")];
    open();
    await press("Pay 60 GRID");
    await waitFor(() => expect(signedOut).toHaveBeenCalled());
    expect(readMonth(PLACE)?.sent).toBeUndefined(); // nothing is on its way
  });

  it("sells nothing where nothing can be sold", async () => {
    price = undefined;
    const first = open();
    expect(await screen.findByText(/No month is sold right now/)).toBeInTheDocument();
    expect(document.body, "what is there without one").toHaveTextContent("2 GB a month are free on each of your devices.");
    expect(screen.getByRole("link", { name: "See the VPN" })).toHaveAttribute("href", "/vpn");
    first.unmount();

    own = false;
    const second = open();
    expect(await screen.findByText(/Only whoever looks after it can buy/)).toBeInTheDocument();
    second.unmount();

    [own, price, frozen] = [true, String(60n * GRID), true];
    open();
    expect(await screen.findByText(/Your GRID cannot be used right now/)).toBeInTheDocument();
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("sells nothing in a browser that keeps nothing", async () => {
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new DOMException("no", "QuotaExceededError");
    });
    open();
    await press("Get my code");
    expect(await screen.findByText(/This browser keeps nothing/)).toBeInTheDocument();
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("does not count a copy that the browser refused", async () => {
    copied.mockRejectedValue(new DOMException("no", "NotAllowedError"));
    open();
    await press("Get my code");
    await press("Copy the code");
    expect(await screen.findByText(/Your browser did not copy it/)).toBeInTheDocument();
    noPay();
  });

  it("takes the code out of this browser only after it was shown once more", async () => {
    keep({ code: CODE, kept: true, paid: 1 });
    open();
    await press("Take the code out");
    const sheet = screen.getByRole("dialog");
    expect(sheet).toHaveTextContent(grouped(CODE));
    const out = within(sheet).getByRole("button", { name: "Take it out" });
    await waitFor(() => expect(out.closest("[aria-disabled]")).toBeNull());
    fireEvent.click(out);
    await heading("A month of the VPN");
    expect(window.localStorage.getItem(PLACE)).toBeNull();
  });
});

/** What the second reading found. */
describe("a month of the VPN, when something goes wrong or somebody else is there", () => {
  const DOUBT = "We do not know yet whether this code is paid.";
  /** Somebody looks at another tab and comes back: the balance is read again. It is every 20 seconds too. */
  const comesBack = () => act(async () => void document.dispatchEvent(new Event("visibilitychange")));
  const page = () => screen.getByTestId("vpn-month");
  const nothingToPress = () => {
    noPay();
    for (const name of ["Get my code", "I have a code already", "Add a month", "Take the code out"]) expect(screen.queryByRole("button", { name })).toBeNull();
    expect(screen.queryByRole("link", { name: "Buy GRID" })).toBeNull();
    expect(document.body).not.toHaveTextContent(/not paid yet/);
  };

  it("asks by itself after a lost answer, and never says before it knows that the code is not paid", async () => {
    keep({ code: CODE, kept: true, paid: 0 });
    [fate, quiet] = [["answer lost"], 1];
    open();
    await press("Pay 60 GRID");
    expect(await screen.findByRole("heading", { name: DOUBT })).toBeInTheDocument();
    expect(page()).toHaveTextContent("There was no answer to your payment. We ask again by ourselves, and then you see it here.");
    await comesBack(); // 40 GRID are left, which is less than a month costs
    expect(has).toBe(40n * GRID);
    expect(screen.getByTestId("month-code")).toHaveTextContent(grouped(CODE));
    nothingToPress();
    await heading("Your month is paid."); // it asks every 3 seconds
    expect(bought()).toHaveLength(1);
    expect(readMonth(PLACE)).toMatchObject({ code: CODE, paid: 1, sent: undefined });
  });

  it("takes a no for an answer only when the payment cannot arrive any more, also after a reload", async () => {
    keep({ code: CODE, kept: true, paid: 0 });
    fate = ["never arrives"];
    const first = open();
    await press("Pay 60 GRID");
    await screen.findByRole("heading", { name: DOUBT });
    nothingToPress();
    first.unmount();
    open();
    await screen.findByRole("heading", { name: DOUBT });
    nothingToPress();

    vi.setSystemTime(Date.now() + 31_000);
    expect(await screen.findByText("The payment did not arrive, and nothing was taken. You can press again.")).toBeInTheDocument();
    await settled();
    await press("Pay 60 GRID");
    await heading("Your month is paid.");
    expect(new Set(bought().map((b) => b.paid))).toEqual(new Set([await paidWith(CODE, 1)]));
    expect(has).toBe(40n * GRID);
  });

  it("says the same of one month more, and takes no other payment until it knows", async () => {
    keep({ code: CODE, kept: true, paid: 1 });
    paid.add(await paidWith(CODE, 1));
    [fate, quiet] = [["answer lost"], 1];
    open();
    await press("Add a month");
    await settled();
    await press("Pay 60 GRID");
    expect(await screen.findByText(/so we do not know yet whether it is paid/)).toBeInTheDocument();
    await comesBack();
    nothingToPress();
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Your month is paid.");
    expect(await screen.findByText("One month more is paid.")).toBeInTheDocument();
    expect(screen.getByTestId("months")).toHaveTextContent("2 months are paid");
    expect(bought()).toHaveLength(1);
  });

  it("does not take a refused question for a no", async () => {
    keep({ code: CODE, kept: true, paid: 0 });
    paid.add(await paidWith(CODE, 1));
    has = 40n * GRID;
    refuses = new ApiError(429, "rate_limited", "slow down");
    open();
    await screen.findByRole("heading", { name: DOUBT });
    nothingToPress();
  });

  it("says before the code, and before somebody buys GRID for it, which devices can use a month today", async () => {
    const before = (button: HTMLElement) =>
      expect(screen.getByTestId("today").compareDocumentPosition(button) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    let one = open();
    before(await screen.findByRole("button", { name: "Get my code" }));
    expect(places()).toEqual(["Linux", "iPhone"]);
    expect(screen.getByTestId("today")).toHaveTextContent("Not on the Mac, Windows and Android yet.");
    one.unmount();
    one = open(true);
    before(await screen.findByRole("button", { name: "Get my code" }));
    expect(places()).toEqual(["Mac", "Linux", "iPhone"]);
    expect(screen.getByTestId("today")).toHaveTextContent("Not on Windows and Android yet.");
    expect(screen.getByTestId("today")).toHaveTextContent("With the ioGrid app, which is by invitation.");
    one.unmount();
    one = open(true, PERSON, null, true);
    before(await screen.findByRole("button", { name: "Get my code" }));
    expect(places()).toEqual(["Mac", "Windows", "Linux", "iPhone"]);
    expect(screen.getByTestId("today")).toHaveTextContent("Not on Android yet.");
    expect(screen.getByRole("link", { name: "Get the app for Windows" })).toHaveAttribute("href", "/vpn?on=windows#windows");
    one.unmount();
    one = open(true, PERSON, null, true, false, true);
    before(await screen.findByRole("button", { name: "Get my code" }));
    expect(places()).toEqual(["Mac", "Windows", "Android", "Linux", "iPhone"]);
    expect(screen.getByTestId("today")).not.toHaveTextContent("Not on");
    one.unmount();
    has = 12n * GRID;
    open();
    before(await screen.findByRole("link", { name: "Buy GRID" }));
  });

  it.each([
    ["Mac", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)", "MacIntel", 0, ["This Mac", "Linux", "iPhone"], false],
    ["Linux", "Mozilla/5.0 (X11; Linux x86_64) Firefox/140.0", "Linux x86_64", 0, ["This computer with Linux", "Mac", "iPhone"], false],
    ["iPhone", "Mozilla/5.0 (iPhone; CPU iPhone OS 26_1 like Mac OS X)", "iPhone", 5, ["This iPhone", "Mac", "Linux"], false],
    ["Windows", "Mozilla/5.0 (Windows NT 10.0; Win64; x64)", "Win32", 0, ["Mac", "Linux", "iPhone"], false],
    ["Windows", "Mozilla/5.0 (Windows NT 10.0; Win64; x64)", "Win32", 0, ["This Windows PC", "Mac", "Linux", "iPhone"], true],
  ] as const)("has the way for the device in front first: %s", async (device, userAgent, platform, maxTouchPoints, order, windows) => {
    for (const [name, value] of Object.entries({ userAgent, platform, maxTouchPoints })) Object.defineProperty(window.navigator, name, { value, configurable: true });
    open(true, PERSON, device, windows);
    await screen.findByRole("button", { name: "Get my code" });
    expect(places()).toEqual(order);
    for (const name of ["userAgent", "platform", "maxTouchPoints"]) Reflect.deleteProperty(window.navigator, name);
  });

  it("says what an Android phone does with the code, once its app is there", async () => {
    keep({ code: CODE, kept: true, paid: 1 });
    paid.add(await paidWith(CODE, 1));
    open(true, PERSON, "Android", false, false, true);
    expect(await screen.findByText(/^Open ioGrid, tap what is left of your free 2 GB/)).toHaveTextContent("“I have a month on another device”. Type or paste the code.");
    expect(screen.getByRole("link", { name: "Get the app for Android" })).toHaveAttribute("href", "/vpn#android");
  });

  it("sends whoever has the panel on Linux to it, and the others to the command", async () => {
    const line = () => screen.getByText("Linux").closest("li")!;
    const offer = open(true, PERSON, "Linux", true, true);
    await screen.findByRole("button", { name: "Get my code" });
    expect(line()).not.toHaveTextContent("command");
    expect(within(line()).getByRole("link", { name: /^Get the app/ })).toHaveAttribute("href", "/vpn?on=linux#linux");
    offer.unmount();
    keep({ code: CODE, kept: true, paid: 1 });
    const has = open(true, PERSON, "Linux", true, true);
    expect(await screen.findByText(/Open “ioGrid VPN” from your programs, and choose “I have a month on another device”\. Paste the code\./)).toBeInTheDocument();
    expect(screen.queryByText(/iogrid-vpn month/)).toBeNull();
    has.unmount();
    open(true, PERSON, "Linux", true);
    expect(await screen.findByText(/Type “iogrid-vpn month” in a terminal/)).toBeInTheDocument();
  });

  it("says it once more beside the button that pays", async () => {
    keep({ code: CODE, kept: true, paid: 0 });
    const one = open(true, PERSON, null, true);
    await settled();
    expect(screen.getByTestId("works")).toHaveTextContent("It works today on the Mac, on Windows and on Linux, and on the iPhone with the ioGrid app, which is by invitation.");
    one.unmount();
    open(true);
    await settled();
    const works = screen.getByTestId("works");
    expect(works).toHaveTextContent("It works today on the Mac and on Linux, and on the iPhone with the ioGrid app, which is by invitation.");
    expect(works.compareDocumentPosition(screen.getByRole("button", { name: /^Pay/ })) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it("names the team wherever its balance pays", async () => {
    workspace = TEAM;
    const notHis = () => expect(page()).not.toHaveTextContent(/your balance|your GRID|you have \d/i);
    const few = open();
    has = 200n * GRID;
    await comesBack();
    expect(await screen.findByText(/It comes from the balance of Film club/)).toHaveTextContent("Then it has 140 GRID.");
    expect(page()).toHaveTextContent("Film club has 200");
    notHis();
    await press("Get my code");
    await press("I wrote it down");
    await settled();
    expect(page()).toHaveTextContent("It comes from the balance of Film club.");
    notHis();
    await press("Pay 60 GRID");
    await heading("Your month is paid.");
    expect(bought()[0].workspace_id).toBe(TEAM);
    await press("Add a month");
    await waitFor(() => expect(screen.getByRole("dialog")).toHaveTextContent("It comes from the balance of Film club. It has 140 GRID, and then 80."));
    few.unmount();
    has = 12n * GRID;
    open();
    expect(await screen.findByText("It costs 60 GRID, and Film club has 12 to use.")).toBeInTheDocument();
    notHis();
  });

  it("lets nobody take the code out while a payment is on its way, here or in another tab", async () => {
    keep({ code: CODE, kept: true, paid: 0 });
    let go = () => {};
    holds = new Promise<void>((r) => (go = r));
    const first = open();
    await screen.findByRole("button", { name: "Take the code out" });
    await press("Pay 60 GRID");
    await waitFor(() => expect(bought()).toHaveLength(1));
    expect(screen.queryByRole("button", { name: "Take the code out" })).toBeNull();
    await comesBack(); // the balance knows it before we hear it
    expect(screen.queryByRole("link", { name: "Buy GRID" })).toBeNull();
    expect(document.body).not.toHaveTextContent(/not paid yet/);
    await act(async () => go());
    await heading("Your month is paid.");
    first.unmount();

    for (const month of [{ paid: 1 }, { paid: 2 }]) {
      keep({ code: CODE, kept: true, ...month, sent: Date.now() });
      const other = open();
      await screen.findByTestId("month-code");
      expect(screen.queryByRole("button", { name: "Take the code out" })).toBeNull();
      other.unmount();
    }
  });

  it("leaves the payment of another tab alone that came in the same moment, and only asks", async () => {
    keep({ code: CODE, kept: true, paid: 0 });
    open();
    await settled();
    // The other tab has written it down, and this one has not heard of it yet.
    keep({ code: CODE, kept: true, paid: 0, sent: Date.now() });
    fate = [new ApiError(429, "too_many", "wait")];
    await press("Pay 60 GRID");
    await screen.findByRole("heading", { name: "We do not know yet whether this code is paid." });
    expect(bought()).toHaveLength(0);
    expect(screen.queryByRole("button", { name: "Take the code out" })).toBeNull();
    expect(readMonth(PLACE)?.sent).toBeTruthy();
  });

  it("leaves the payment of another tab alone that is written down while the question of this one is refused", async () => {
    keep({ code: CODE, kept: true, paid: 0 });
    open();
    await settled();
    const at = Date.now();
    meanwhile = () => keep({ code: CODE, kept: true, paid: 0, sent: at });
    refuses = new ApiError(429, "too_many", "wait");
    await press("Pay 60 GRID");
    await waitFor(() => expect(screen.queryByText(/Too many tries|a moment|wait/i)).not.toBeNull());
    expect(bought()).toHaveLength(0);
    expect(readMonth(PLACE)?.sent).toBe(at);
  });

  it("does not put a code back that was taken out while it was paid, and shows it once more", async () => {
    keep({ code: CODE, kept: true, paid: 0 });
    let go = () => {};
    holds = new Promise<void>((r) => (go = r));
    open();
    await press("Pay 60 GRID");
    await waitFor(() => expect(bought()).toHaveLength(1));
    window.localStorage.removeItem(PLACE);
    act(() => void window.dispatchEvent(new StorageEvent("storage", { key: PLACE })));
    await act(async () => go());
    expect(await screen.findByText(/A month is paid with the code 0123-4567-89AB-CDEF-GHJK/)).toHaveTextContent("write it down");
    expect(window.localStorage.getItem(PLACE)).toBeNull();
  });

  it("shows a code only to the person who was signed in when it was made", async () => {
    workspace = TEAM;
    const anna = open();
    await press("Get my code");
    const code = (await screen.findByTestId("month-code")).textContent!;
    anna.unmount();
    const ben = open(false, "44444444-4444-4444-8444-444444444444");
    await screen.findByRole("button", { name: "Get my code" });
    expect(document.body).not.toHaveTextContent(code);
    ben.unmount();
    open();
    expect(await screen.findByTestId("month-code")).toHaveTextContent(code);
  });

  it("takes a press between the answer and the end of the question for nothing", async () => {
    has = 300n * GRID;
    keep({ code: CODE, kept: true, paid: 1 });
    paid.add(await paidWith(CODE, 1));
    open();
    await press("Add a month");
    await settled();
    const pay = within(screen.getByRole("dialog")).getByRole("button", { name: "Pay 60 GRID" });
    let pressed = false;
    const seen = new MutationObserver(() => {
      if (pressed || !screen.getByTestId("months").textContent!.startsWith("2 months")) return;
      pressed = true;
      const now = screen.queryByRole("dialog");
      fireEvent.click(now ? within(now).getByRole("button", { name: /^Pay/ }) : pay);
    });
    seen.observe(document.body, { subtree: true, childList: true, characterData: true, attributes: true });
    fireEvent.click(pay);
    await screen.findByText("One month more is paid.");
    await new Promise((r) => setTimeout(r, 300));
    seen.disconnect();
    expect(pressed).toBe(true);
    expect(paid.size).toBe(2);
    expect(has).toBe(240n * GRID);
  });

  it("has plain words for too many tries, and the code stays ready to be paid", async () => {
    keep({ code: CODE, kept: true, paid: 0 });
    fate = [new ApiError(429, "rate_limited", "slow down")];
    open();
    await press("Pay 60 GRID");
    expect(await screen.findByText("Those were too many tries at once. Wait a minute, then press again. Nothing was taken.")).toBeInTheDocument();
    await press("Pay 60 GRID");
    await heading("Your month is paid.");
  });

  it("does not say for ever that the month is paid", async () => {
    const DAY = 86_400_000;
    has = 300n * GRID;
    keep({ code: CODE, kept: true, paid: 0 });
    const first = open();
    await press("Pay 60 GRID");
    await heading("Your month is paid.");
    first.unmount();
    vi.setSystemTime(Date.now() + 29 * DAY);
    const then = open();
    await heading("Your month is paid.");
    then.unmount();
    vi.setSystemTime(Date.now() + 2 * DAY);
    open();
    await heading("Your month may be over.");
    expect(screen.getByTestId("months")).toHaveTextContent("It was paid more than 30 days ago. Your devices show until when it runs.");
    expect(await screen.findByText(/If the last one still runs, it goes on after that/)).toBeInTheDocument();
  });

  it("does not take a file for saved that nobody has seen", async () => {
    open();
    await press("Get my code");
    await press("Save as a file");
    expect(await screen.findByText(/Look among your downloads/)).toBeInTheDocument();
    noPay();
    await press("The file is there");
    await settled();
  });

  it("loads the next page with each link away from it, so that its own policy ends with it", async () => {
    open();
    await screen.findByRole("button", { name: "Get my code" });
    const heard = vi.fn((e: Event) => e.preventDefault());
    document.body.addEventListener("click", heard);
    fireEvent.click(screen.getByRole("link", { name: "Balance" }));
    expect(heard).not.toHaveBeenCalled(); // so Next.js does not hear it either
    fireEvent.click(screen.getByRole("heading", { level: 1 }));
    expect(heard).toHaveBeenCalled();
    document.body.removeEventListener("click", heard);
  });
});
