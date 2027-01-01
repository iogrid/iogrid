/** The page of a person with the balance, and the page of all balances: what one of us can do there, and what is sent. */
import "@testing-library/jest-dom/vitest";

import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { toast } from "sonner";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { AllBalances } from "@/components/money/all-balances";
import { type BalanceLine, wordsOf } from "@/components/money/happened";
import { remember } from "@/components/people/find";
import { Person } from "@/components/people/person";
import * as api from "@/lib/api";
import { ApiError, type ApiClient } from "@/lib/api";
import { formatGrid, formatUnits, parseGrid } from "@/lib/grid";

// A press that comes at once is taken: nobody waits a second here (lib/use-settled.ts).
vi.mock("@/lib/use-settled", () => ({ useSettled: () => true }));

const BALANCE = "2222abcd-2222-4222-8222-222222222222";
const STOPPED = "33333333-3333-4333-8333-333333333333";
const USER = "99999999-9999-4999-8999-999999999999";
const BUILD = "0123456789abcdef0123456789abcdef";
const PHONE = "fedcba9876543210fedcba9876543210";
const now = new Date().toISOString();
const HISTORY = `/api/v1/admin/credit/accounts/${BALANCE}/balance`;

const get = vi.fn();
const post = vi.fn();
const put = vi.fn();
let history: object;
/** The numbers whose VPN is stopped. */
let noVpn: string[];
beforeEach(() => {
  noVpn = [];
  // On a busy machine a test comes many seconds after the file was read, and "just now" is over by then.
  vi.useFakeTimers({ toFake: ["Date"], now: new Date(now) });
  history = { available: "1500000000", reserved: "30000000000", frozen: false, lines: [{ id: 1, at: now, kind: "grant", amount: "1500000000" }] };
  get.mockImplementation(async (path: string) => {
    if (path.endsWith("/balance")) return history;
    if (path === "/api/v1/admin/people/accounts") return { accounts: [{ user: USER, mail: "person@example.com", since: now, workspaces: [BALANCE, STOPPED] }], more: false };
    const customer = path.match(/\/vpn\/customers\/(.+)\/stop$/)?.[1];
    if (customer) return noVpn.includes(customer) ? { stopped: true, reason: "It sent spam.", stopped_at: now } : { stopped: false };
    expect(path).toBe("/api/v1/admin/credit");
    return {
      accounts: [
        { workspace_id: STOPPED, available: "0", reserved: "0", frozen_at: now, frozen_why: "abuse", updated_at: now },
        { workspace_id: BALANCE, available: "1500000000", reserved: "30000000000", earned: "850000000", updated_at: now },
      ],
      open_holds: [
        { build_id: BUILD, workspace_id: BALANCE, reserved: "30000000000", charged: "0", created_at: now },
        { build_id: PHONE, workspace_id: STOPPED, reserved: "1000000000", charged: "0", created_at: now, phone_id: USER },
      ],
    };
  });
  post.mockImplementation(async (path: string) =>
    path === "/api/v1/admin/providers/list"
      ? { providers: [{ id: { value: STOPPED }, ownerUserId: { value: USER }, displayName: "Mac mini" }, { id: { value: BALANCE }, displayName: "Of somebody else" }] }
      : { charged: "6000000000" },
  );
  put.mockResolvedValue({ stopped: true, before: false });
  vi.spyOn(api, "browserApi").mockReturnValue({ get, post, put } as unknown as ApiClient);
  vi.spyOn(toast, "error");
  vi.spyOn(toast, "success");
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.restoreAllMocks();
  get.mockReset();
  post.mockReset();
  put.mockReset();
});

const sent = () => post.mock.calls.filter(([path]) => path !== "/api/v1/admin/providers/list");
const looks = () => get.mock.calls.filter(([path]) => path === HISTORY).length;
const press = (name: string) => fireEvent.click(screen.getByRole("button", { name }));
const type = (form: string, label: string, value: string) =>
  fireEvent.change(within(screen.getByRole("form", { name: form })).getByLabelText(label), { target: { value } });
const submit = (form: string) => fireEvent.submit(screen.getByRole("form", { name: form }));
const amount = (form: string, much: string, why = "trial") => {
  type(form, "How many GRID", much);
  type(form, "Why, for our record", why);
};

describe("amounts", () => {
  it("are exact in both directions", () => {
    for (const [text, units, shown] of [
      ["0.5", "500000000", "0.5 GRID"],
      ["1000", "1000000000000", "1,000 GRID"],
      ["0.000000001", "1", "0.000000001 GRID"],
      [" 12.340 ", "12340000000", "12.34 GRID"],
      // More digits than a number can hold.
      ["999999999.999999999", "999999999999999999", "999,999,999.999999999 GRID"],
    ] as const) {
      expect(parseGrid(text), text).toBe(units);
      expect(formatGrid(units), text).toBe(shown);
    }
    expect(formatGrid("0")).toBe("0 GRID");
    expect(formatUnits("1050000", 6, "USDC")).toBe("1.05 USDC");
    expect(formatUnits("1000", 0, "X")).toBe("1,000 X");
    expect(formatGrid("-70500000000")).toBe("-70.5 GRID");
    expect(formatGrid("-500000000")).toBe("-0.5 GRID");
  });

  it("are refused when they could mean something else", () => {
    for (const text of ["", "0", "0.0", "-1", "1,5", "1,000", "1e3", "0x10", ".5", "5.", "1.0000000001", "ten"]) {
      expect(parseGrid(text), text).toBeNull();
    }
  });
});

describe("a person with a balance", () => {
  async function open(props: Partial<React.ComponentProps<typeof Person>> = { balance: BALANCE }) {
    render(<Person {...props} />);
    if (props.balance) await screen.findByTestId("balance");
  }

  it("shows what is there, what is held, what happened, and the Macs", async () => {
    await open({ user: USER, balance: BALANCE });
    expect(screen.getByRole("heading", { level: 1, name: "A person" })).toBeInTheDocument();
    expect(screen.getByTestId("balance")).toHaveTextContent("1.5 GRID");
    expect(screen.getByText(/30 GRID more are held for what runs now/)).toBeInTheDocument();
    expect(screen.getByText("Given by us")).toBeInTheDocument();
    expect(await screen.findByText(`Since just now. ${BUILD}`)).toBeInTheDocument();
    expect(screen.queryByText(new RegExp(PHONE))).toBeNull();
    expect(await screen.findByRole("link", { name: "Mac mini" })).toHaveAttribute("href", `/people/macs/${STOPPED}`);
    expect(screen.queryByText("Of somebody else")).toBeNull();
  });

  it("has the VPN stopped by every number of theirs, beside the balance", async () => {
    await open({ user: USER, balance: BALANCE });
    fireEvent.click(await screen.findByRole("button", { name: "Stop the VPN" }));
    fireEvent.change(screen.getByLabelText("What the customer reads"), { target: { value: "It sent spam." } });
    put.mockResolvedValueOnce({}).mockRejectedValueOnce(new Error("vpn-svc does not answer"));
    press("Stop it");
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith("Only 1 of 3 numbers of this customer are changed for certain. Try it again: vpn-svc does not answer"));
    put.mockClear();
    noVpn = [USER, BALANCE, STOPPED];
    press("Stop it");
    expect(await screen.findByText(/^The VPN is stopped since/)).toBeInTheDocument();
    expect(screen.getByText("The VPN of the customer is stopped. They read why.")).toBeInTheDocument();
    expect(put.mock.calls).toEqual(noVpn.map((n) => [`/api/v1/admin/vpn/customers/${n}/stop`, { stopped: true, reason: "It sent spam." }]));
    expect(screen.queryByRole("button", { name: "Stop the VPN" })).toBeNull();

    put.mockClear();
    noVpn = [];
    press("Let the VPN go on");
    press("Let it go on");
    expect(await screen.findByRole("button", { name: "Stop the VPN" })).toBeInTheDocument();
    expect(put.mock.calls.map(([, body]) => body)).toEqual([{ stopped: false }, { stopped: false }, { stopped: false }]);
  });

  it("whose VPN is stopped by one number only can be stopped by the others", async () => {
    noVpn = [USER];
    await open({ user: USER, balance: BALANCE });
    expect(await screen.findByText(/It is not stopped for all of their numbers/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Stop the VPN" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Let the VPN go on" })).toBeInTheDocument();
  });

  it("says each amount to the last digit", async () => {
    history = {
      available: "-1500000001", reserved: "0", frozen: false,
      lines: [{ id: 2, at: now, kind: "takeback", amount: "-1500000002" }, { id: 1, at: now, kind: "grant", amount: "1" }],
    };
    await open();
    expect(screen.getByTestId("balance")).toHaveTextContent("−1.5 GRID");
    expect(screen.getByText(/^Exactly -1.500000001 GRID\. Nothing is held\./)).toBeInTheDocument();
    expect(screen.getAllByTestId("line").map((l) => l.lastChild!.textContent)).toEqual(["−1.500000002 GRID", "+0.000000001 GRID"]);
  });

  it("knows the address only when somebody has just looked for it", async () => {
    remember("person@example.com", { user: USER, workspace: BALANCE, invited: true, since: now });
    await open({ user: USER, balance: BALANCE });
    expect(screen.getByRole("heading", { level: 1, name: "person@example.com" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Write to them" })).toHaveAttribute("href", expect.stringMatching(/^mailto:person/));
    expect(JSON.stringify([...get.mock.calls, ...post.mock.calls])).not.toContain("person@example.com");
    expect(window.location.href).not.toContain("person");
  });

  it("says when nothing has ever happened with a balance of this number", async () => {
    history = { available: "0", reserved: "0", frozen: false, lines: [] };
    await open();
    expect(screen.getByRole("alert")).toHaveTextContent("Check the number");
  });

  it("looks into it once, and again after something was done: each look is written down", async () => {
    await open();
    expect(looks()).toBe(1);
    amount("Give GRID", "5");
    submit("Give GRID");
    await screen.findByText("5 GRID given.");
    await waitFor(() => expect(looks()).toBe(2));
  });

  it("gives the same GRID once after a lost connection, and new ones after a yes", async () => {
    await open();
    amount("Give GRID", "100");
    post.mockRejectedValueOnce(new Error("Failed to fetch"));
    submit("Give GRID");
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith("Failed to fetch"));
    submit("Give GRID");
    expect(await screen.findByText("100 GRID given.")).toBeInTheDocument();
    amount("Give GRID", "100");
    submit("Give GRID");
    await waitFor(() => expect(sent()).toHaveLength(3));
    const ids = sent().map(([path, body]) => {
      expect(path).toBe("/api/v1/admin/credit/grants");
      expect(body).toMatchObject({ workspace_id: BALANCE, amount: "100000000000", reason: "trial" });
      return (body as { id: string }).id;
    });
    expect(ids[1]).toBe(ids[0]);
    expect(ids[2]).not.toBe(ids[0]);
  });

  it("says so when the lost try has arrived and the form was changed since", async () => {
    await open();
    amount("Give GRID", "200");
    post.mockRejectedValueOnce(new ApiError(409, "other_content", "x"));
    submit("Give GRID");
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith(expect.stringContaining("Look at the balance")));
    await waitFor(() => expect(looks()).toBe(2));
    submit("Give GRID");
    await waitFor(() => expect(sent()).toHaveLength(2));
    expect(sent()[1]![1].id).not.toBe(sent()[0]![1].id);
  });

  it("sends no amount that it does not understand", async () => {
    await open();
    amount("Give GRID", "1,5");
    submit("Give GRID");
    expect(screen.getByRole("alert")).toHaveTextContent("The amount");
    expect(sent()).toEqual([]);
  });

  it("takes GRID back once, also when the answer got lost and the question was closed meanwhile", async () => {
    await open();
    press("Take GRID back");
    amount("Take GRID back", "100", "a mistake");
    post.mockRejectedValueOnce(new Error("Failed to fetch"));
    submit("Take GRID back");
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith("Failed to fetch"));
    press("Not now");
    press("Take GRID back");
    submit("Take GRID back");
    expect(await screen.findByText("100 GRID taken back.")).toBeInTheDocument();
    expect(sent()[1]).toEqual(sent()[0]);
    expect(sent()[0]).toEqual([
      "/api/v1/admin/credit/takebacks",
      { id: expect.any(String), workspace_id: BALANCE, amount: "100000000000", reason: "a mistake" },
    ]);
  });

  it("stops a balance, and lets one that is stopped go on", async () => {
    await open();
    press("Stop the balance");
    type("Stop the balance", "Why, for our record", "abuse");
    history = { ...history, frozen: true };
    submit("Stop the balance");
    expect(await screen.findByText("The balance is stopped.")).toBeInTheDocument();
    expect(await screen.findByText("It is stopped.")).toBeInTheDocument();
    press("Let it go on");
    type("Let it go on", "Why, for our record", "a mistake");
    submit("Let it go on");
    expect(await screen.findByText("The balance goes on.")).toBeInTheDocument();
    expect(sent()).toEqual([
      [`/api/v1/admin/credit/accounts/${BALANCE}/freeze`, { frozen: true, reason: "abuse" }],
      [`/api/v1/admin/credit/accounts/${BALANCE}/freeze`, { frozen: false, reason: "a mistake" }],
    ]);
  });

  it("can be stopped also when what happened cannot be read", async () => {
    const all = get.getMockImplementation()!;
    get.mockImplementation(async (path: string) => {
      if (path.endsWith("/balance")) throw new Error("no answer");
      return all(path);
    });
    render(<Person balance={BALANCE} />);
    expect(await screen.findByRole("alert")).toHaveTextContent("The balance could not be loaded: no answer");
    press("Stop the balance");
    type("Stop the balance", "Why, for our record", "abuse");
    submit("Stop the balance");
    expect(await screen.findByText("The balance is stopped.")).toBeInTheDocument();
    expect(sent()).toEqual([[`/api/v1/admin/credit/accounts/${BALANCE}/freeze`, { frozen: true, reason: "abuse" }]]);
  });

  it("gives back what holds GRID", async () => {
    await open();
    fireEvent.click(await screen.findByRole("button", { name: `Give the GRID back of ${BUILD}` }));
    type("Give the GRID of a build back", "Why, for our record", "our store was away");
    submit("Give the GRID of a build back");
    expect(await screen.findByText(/6 GRID given back/)).toBeInTheDocument();
    expect(sent()).toEqual([[`/api/v1/admin/credit/holds/${BUILD}/refund`, { reason: "our store was away" }]]);
  });

  it("does not guess the balance of an owner whose number is all that is known", async () => {
    await open({ user: USER });
    expect(await screen.findByRole("link", { name: "Mac mini" })).toBeInTheDocument();
    expect(screen.queryByRole("form")).toBeNull();
    expect(get.mock.calls).toEqual([[`/api/v1/admin/people/${USER}/requests`]]); // nothing about a balance
  });
});

describe("what happened", () => {
  const line = (more: Partial<BalanceLine>) => ({ id: 1, at: now, kind: "close", amount: "-1", ...more });
  it.each([
    [{ kind: "topup", test: true }, "Bought", "A test payment: nobody was charged."],
    [{ minutes: 1 }, "A build", "Ran for 1 minute."],
    [{ phone: true, minutes: 32 }, "A phone", "Open for 32 minutes."],
    [{ kind: "storage", gb: 4 }, "A phone", "Kept for a day, 4 GB."],
    [{ kind: "earned", builds: 2, phones: 1 }, "Earned by a Mac", "For 2 builds and 1 phone."],
    [{ kind: "send", state: "came_back" }, "Sent to a wallet", "It came back."],
    // A kind that the ledger gets later is named, and nothing is made up about it.
    [{ kind: "gift" }, "Changed: gift", undefined],
  ])("says %o", (more, title, rest) => {
    const [first, second] = wordsOf(line(more));
    expect([first, second]).toEqual([title, rest]);
  });
});

describe("all balances", () => {
  async function open() {
    render(<AllBalances />);
    await screen.findByRole("link", { name: "1.5 GRID" });
  }

  it("shows the balances, the stopped one with why, and what holds GRID", async () => {
    await open();
    const [stopped, other] = screen.getAllByTestId("account");
    expect(stopped).toHaveTextContent("Stopped just now: abuse");
    expect(other).toHaveTextContent("30 GRID held. 0.85 GRID came in as earned.");
    expect(within(other!).getByRole("link", { name: "1.5 GRID" })).toHaveAttribute("href", `/people/person?b=${BALANCE}`);
    expect(screen.getAllByTestId("hold").map((h) => h.textContent)).toEqual([
      expect.stringContaining("A build, 30 GRID"),
      expect.stringContaining("A phone, 1 GRID"),
    ]);
  });

  it("gives the GRID of any build back, by its number", async () => {
    await open();
    const form = "Give the GRID of any build back";
    const inside = within(screen.getByRole("form", { name: form, hidden: true }));
    fireEvent.change(inside.getByLabelText("The number of the build"), { target: { value: ` ${BUILD.toUpperCase()} ` } });
    fireEvent.change(inside.getByLabelText("Why, for our record"), { target: { value: "it never ran" } });
    fireEvent.submit(screen.getByRole("form", { name: form, hidden: true }));
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith(expect.stringContaining("6 GRID given back")));
    expect(sent()).toEqual([[`/api/v1/admin/credit/holds/${BUILD}/refund`, { reason: "it never ran" }]]);
  });
});
