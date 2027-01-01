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
import { grouped, paidWith, readMonth } from "@/lib/month";
import { WalletProvider } from "@/lib/wallet";
import { withHome } from "./home-answer";

const OWN = "22222222-2222-4222-8222-222222222222";
const KEY = `iogrid.vpn-month.${OWN}`;
const CODE = "0123456789ABCDEFGHJK";
const GRID = 1_000_000_000n;
const MONTHS = "/api/v1/customer/billing/vpn-months";

let own = true;
vi.mock("@/lib/use-workspace", () => ({
  useWorkspace: () => ({ id: OWN, error: null, all: [{ id: OWN, name: "sam", own }] }),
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
/** So many questions whether a month is paid get no answer. */
let silences = 0;
/** What happens to the next call to buy instead: the service has done it, and the answer is lost; or it never arrives there. */
let fate: ("answer lost" | "never arrives" | ApiError)[] = [];
const sent = vi.fn();
const copied = vi.fn();

const post = async (path: string, body: { workspace_id: string; paid: string; most?: string }) => {
  sent(path, body);
  if (path === `${MONTHS}/paid`) {
    if (silences-- > 0) throw new ApiError(503, "unavailable", "no answer");
    return { paid: paid.has(body.paid) };
  }
  const next = fate.shift();
  if (next === "never arrives") throw new TypeError("Failed to fetch");
  if (next instanceof ApiError) throw next;
  if (!paid.has(body.paid)) {
    if (has < 60n * GRID) throw new ApiError(402, "insufficient_credit", "not enough");
    has -= 60n * GRID;
    paid.add(body.paid);
  }
  if (next === "answer lost") throw new ApiError(503, "unavailable", "no answer");
  return { cost: String(60n * GRID) };
};
const bought = () => sent.mock.calls.filter(([path]) => path === MONTHS).map(([, body]) => body);

beforeEach(() => {
  [own, has, paid, price, frozen, sells, fate, silences] = [true, 100n * GRID, new Set(), String(60n * GRID), false, true, [], 0];
  window.localStorage.clear();
  Object.assign(navigator, { clipboard: { writeText: copied } });
  copied.mockResolvedValue(undefined);
  const get = async (path: string) => {
    if (path.includes("/provide/dashboard")) return { has_provider: false };
    if (path.includes("/customer/credit")) throw new ApiError(503, "unavailable", "no answer");
    if (path.includes("/customer/phones")) return { phones: [], platforms: [] };
    if (path.includes("/earnings")) throw new ApiError(503, "unavailable", "no answer");
    if (path.includes("/billing/balance"))
      return { available: String(has), reserved: "0", frozen, price_per_minute: String(GRID / 2n), low: false, lines: [] };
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

const open = (mac = false) =>
  render(
    <WalletProvider>
      <BuyMonth mac={mac} />
    </WalletProvider>,
  );
const press = async (name: string | RegExp) => fireEvent.click(await screen.findByRole("button", { name }));
const heading = (name: string) => screen.findByRole("heading", { level: 1, name });
const noPay = () => expect(screen.queryByRole("button", { name: /^Pay/ })).toBeNull();
/** A button that has just come takes no press in its first moment. */
const settled = () => waitFor(() => expect(screen.getByRole("button", { name: /^Pay/ }).closest("[aria-disabled]")).toBeNull(), { timeout: 2_000 });
const keep = (month: object) => window.localStorage.setItem(KEY, JSON.stringify(month));

describe("a month of the VPN on the website", () => {
  it("shows the code, pays only when it is kept, and says what to do with it", async () => {
    open(true);
    await heading("A month of the VPN");
    expect(screen.getByTestId("vpn-month")).toHaveTextContent("Five devices at the same time");
    expect(screen.getByTestId("vpn-month")).toHaveTextContent("It does not renew itself");
    expect(await screen.findByText(/It comes from your balance/)).toHaveTextContent("Then you have 40 GRID.");
    await press("Get my code");

    await heading("Keep this code.");
    const { code, kept } = readMonth(OWN)!;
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
    expect(readMonth(OWN)).toEqual({ code, kept: true, paid: 1 });
    expect(screen.getByTestId("month-code")).toHaveTextContent(grouped(code));
    expect(screen.getByRole("img", { name: /QR code/ })).toBeInTheDocument();
    for (const name of ["iPhone", "Mac"]) expect(screen.getByText(name)).toBeInTheDocument();
    for (const name of [/Windows/, /Linux/, /Android/]) expect(document.body).not.toHaveTextContent(name);
  });

  it("never sends the code, nor what a device opens a month with", async () => {
    open();
    await press("Get my code");
    await press("Save as a file");
    await settled();
    await press("Pay 60 GRID");
    await heading("Your month is paid.");
    const { code } = readMonth(OWN)!;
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

  it("stays one month when the answer is lost, and says that it was paid", async () => {
    keep({ code: CODE, kept: true, paid: 0 });
    fate = ["answer lost"];
    open();
    await press("Pay 60 GRID");
    expect(await screen.findByText(/Press again: it stays one month/)).toBeInTheDocument();
    await press("Pay 60 GRID");
    await heading("Your month is paid.");
    expect(screen.getByText(/Nothing was taken a second time/)).toBeInTheDocument();
    expect(paid.size).toBe(1);
    expect(has).toBe(40n * GRID);
  });

  it("sends the same fingerprint again when the first call never arrived", async () => {
    keep({ code: CODE, kept: true, paid: 0 });
    fate = ["never arrives"];
    open();
    await press("Pay 60 GRID");
    await screen.findByText(/Press again: it stays one month/);
    await press("Pay 60 GRID");
    await heading("Your month is paid.");
    expect(new Set(bought().map((b) => b.paid))).toEqual(new Set([await paidWith(CODE, 1)]));
    expect(has).toBe(40n * GRID);
  });

  it("finds a paid month again after the window was closed before the answer", async () => {
    keep({ code: CODE, kept: true, paid: 0 });
    paid.add(await paidWith(CODE, 1));
    open();
    await heading("Your month is paid.");
    expect(screen.getByTestId("month-code")).toHaveTextContent(grouped(CODE));
    expect(readMonth(OWN)?.paid).toBe(1);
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
    expect(await screen.findByText("One moment.")).toBeInTheDocument();
    expect(document.body).not.toHaveTextContent("GRID for 30 days");
    await waitFor(() => screen.getByRole("heading", { level: 1, name: "Your month is paid." }), { timeout: 4_500 });
    expect(screen.getByTestId("vpn-month")).toHaveTextContent("It costs 60 GRID, and you have 40 to use.");
    expect(bought()).toHaveLength(0);
  });

  it("shows a code that is there also when it cannot be paid now", async () => {
    keep({ code: CODE, kept: true, paid: 0 });
    has = 40n * GRID;
    const first = open();
    await heading("Your code is not paid yet.");
    expect(screen.getByTestId("month-code")).toHaveTextContent(grouped(CODE));
    expect(screen.getByRole("link", { name: "Buy GRID" })).toHaveAttribute("href", "/balance/buy?units=20");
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
    act(() => void window.dispatchEvent(new StorageEvent("storage", { key: KEY })));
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
    act(() => void window.dispatchEvent(new StorageEvent("storage", { key: KEY })));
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
    expect(sheet).toHaveTextContent("You have 200 GRID, and then 140.");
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
    expect(readMonth(OWN)).toEqual({ code: CODE, kept: true, paid: 2 });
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
      expect(readMonth(OWN)).toBeNull();
    }
    fireEvent.change(field, { target: { value: grouped(CODE).toLowerCase() } });
    await press("Use this code");
    await heading("Your month is paid.");
    expect(readMonth(OWN)).toEqual({ code: CODE, kept: true, paid: 2 });
    expect(bought()).toHaveLength(0);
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
  });

  it("sells nothing where nothing can be sold", async () => {
    price = undefined;
    const first = open();
    expect(await screen.findByText(/No month is sold right now/)).toBeInTheDocument();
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
    await waitFor(() => expect(out.closest("[aria-disabled]")).toBeNull(), { timeout: 2_000 });
    fireEvent.click(out);
    await heading("A month of the VPN");
    expect(window.localStorage.getItem(KEY)).toBeNull();
  });
});
