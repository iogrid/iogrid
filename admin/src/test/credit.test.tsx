import "@testing-library/jest-dom/vitest";

import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { toast } from "sonner";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Alarms } from "@/app/alarms";
import { CreditPanel } from "@/app/credit/panel";
import * as api from "@/lib/api";
import { ApiError, type ApiClient } from "@/lib/api";
import { formatGrid, formatUnits, parseGrid } from "@/lib/grid";

const WORKSPACE = "2222abcd-2222-4222-8222-222222222222";
const FROZEN = "33333333-3333-4333-8333-333333333333";
const BUILD = "0123456789abcdef0123456789abcdef";
const now = new Date().toISOString();

const get = vi.fn();
const post = vi.fn();
beforeEach(() => {
  vi.spyOn(api, "browserApi").mockReturnValue({ get, post } as unknown as ApiClient);
  vi.spyOn(toast, "error");
  vi.spyOn(toast, "success");
});
afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  get.mockReset();
  post.mockReset();
});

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

const type = (form: string, label: string, value: string) =>
  fireEvent.change(within(screen.getByRole("form", { name: form })).getByLabelText(label), { target: { value } });
const submit = (form: string) => fireEvent.submit(screen.getByRole("form", { name: form }));

describe("the page of the credit", () => {
  let money: object[];
  let receipts: object[];
  let next: string;
  beforeEach(() => {
    [money, receipts, next] = [[], [], ""];
    get.mockImplementation(async (path: string) => path.endsWith("/money") ? { money, all: money.length } : path.endsWith("/receipts") ? { receipts, all: receipts.length, next } : {
      accounts: [
        { workspace_id: FROZEN, available: "0", reserved: "0", frozen_at: now, frozen_why: "abuse", updated_at: now },
        { workspace_id: WORKSPACE, available: "1500000000", reserved: "30000000000", earned: "850000000", updated_at: now },
      ],
      open_holds: [
        { build_id: BUILD, workspace_id: WORKSPACE, reserved: "30000000000", charged: "0", created_at: now },
      ],
    });
  });

  async function open() {
    render(<CreditPanel />);
    await screen.findByText("1.5 GRID");
  }

  it("shows the balances and the open holds", async () => {
    await open();
    expect(within(screen.getByRole("region", { name: "Balances" })).getByText("30 GRID")).toBeInTheDocument();
    expect(within(screen.getByRole("region", { name: "Balances" })).getByText("0.85 GRID")).toBeInTheDocument();
    expect(screen.getByText(/abuse/)).toBeInTheDocument();
    expect(within(screen.getByRole("region", { name: "Open holds" })).getByText(BUILD)).toBeInTheDocument();
  });

  it("sends the same grant again after a lost connection, and a new one after a yes", async () => {
    await open();
    type("Give credit", "Workspace", ` ${WORKSPACE.toUpperCase()} `);
    for (const balance of screen.getAllByTestId("workspace-balance")) expect(balance).toHaveTextContent("Has 1.5 GRID now.");
    type("Give credit", "Amount in GRID", "100");
    type("Give credit", "Reason", "trial");

    post.mockRejectedValueOnce(new Error("Failed to fetch")).mockResolvedValue({});
    submit("Give credit");
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith("Failed to fetch"));
    submit("Give credit");
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith("100 GRID given."));
    type("Give credit", "Amount in GRID", "100");
    type("Give credit", "Reason", "trial");
    submit("Give credit");
    await waitFor(() => expect(post).toHaveBeenCalledTimes(3));

    const sent = post.mock.calls.map(([path, body]) => {
      expect(path).toBe("/api/v1/admin/credit/grants");
      expect(body).toMatchObject({ workspace_id: WORKSPACE, amount: "100000000000", reason: "trial" });
      return (body as { id: string }).id;
    });
    expect(sent[1]).toBe(sent[0]);
    expect(sent[2]).not.toBe(sent[0]);
  });

  it("says so when the lost try has arrived and the form was changed since", async () => {
    await open();
    type("Give credit", "Workspace", WORKSPACE);
    type("Give credit", "Amount in GRID", "200");
    type("Give credit", "Reason", "trial");
    post.mockRejectedValueOnce(new ApiError(409, "other_content", "x")).mockResolvedValue({});
    submit("Give credit");
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith(expect.stringContaining("Look at the balance")));
    expect(get.mock.calls.filter(([path]) => path === "/api/v1/admin/credit")).toHaveLength(2);
    submit("Give credit");
    await waitFor(() => expect(post).toHaveBeenCalledTimes(2));
    expect(post.mock.calls[1]![1].id).not.toBe(post.mock.calls[0]![1].id);
  });

  it("sends no amount that it does not understand", async () => {
    await open();
    type("Give credit", "Workspace", WORKSPACE);
    type("Give credit", "Amount in GRID", "1,5");
    type("Give credit", "Reason", "trial");
    submit("Give credit");
    expect(toast.error).toHaveBeenCalledWith(expect.stringContaining("The amount"));
    expect(post).not.toHaveBeenCalled();
  });

  it("refunds the build that was chosen", async () => {
    await open();
    fireEvent.click(screen.getByRole("button", { name: `Choose ${BUILD}` }));
    type("Give the charge of a build back", "Reason", "our store was away");
    post.mockResolvedValue({ charged: "6000000000" });
    submit("Give the charge of a build back");
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith(expect.stringContaining("6 GRID given back")));
    expect(post).toHaveBeenCalledWith(`/api/v1/admin/credit/holds/${BUILD}/refund`, { reason: "our store was away" });
  });

  it("freezes a workspace, and unfreezes one that is frozen", async () => {
    await open();
    post.mockResolvedValue({});
    fireEvent.click(screen.getByRole("button", { name: `Choose ${WORKSPACE}` }));
    type("Freeze a workspace", "Reason", "abuse");
    submit("Freeze a workspace");
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
    fireEvent.click(screen.getByRole("button", { name: `Choose ${FROZEN}` }));
    type("Unfreeze a workspace", "Reason", "a mistake");
    submit("Unfreeze a workspace");
    await waitFor(() => expect(post).toHaveBeenCalledTimes(2));
    expect(post.mock.calls).toEqual([
      [`/api/v1/admin/credit/accounts/${WORKSPACE}/freeze`, { frozen: true, reason: "abuse" }],
      [`/api/v1/admin/credit/accounts/${FROZEN}/freeze`, { frozen: false, reason: "a mistake" }],
    ]);
  });

  it("takes credit back, once also when the answer got lost", async () => {
    await open();
    type("Take credit back", "Workspace", WORKSPACE);
    type("Take credit back", "Amount in GRID", "100");
    type("Take credit back", "Reason", "a mistake");
    post.mockRejectedValueOnce(new Error("Failed to fetch")).mockResolvedValue({});
    submit("Take credit back");
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith("Failed to fetch"));
    submit("Take credit back");
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith("100 GRID taken back."));
    expect(post.mock.calls[1]).toEqual(post.mock.calls[0]);
    expect(post.mock.calls[0]).toEqual([
      "/api/v1/admin/credit/takebacks",
      { id: expect.any(String), workspace_id: WORKSPACE, amount: "100000000000", reason: "a mistake" },
    ]);
  });

  const entry = {
    id: 7, transaction: "the signature", sender: "the wallet of a customer", amount: "300000000000",
    note: "seen on the chain", noted_by: "an operator", checked: true, created_at: now,
  };

  it("writes money down, once for a transaction", async () => {
    await open();
    expect(screen.queryByTestId("money")).toBeNull();
    const form = "Write money down";
    type(form, "Signature of the transaction", " theSignature ");
    type(form, "Amount in GRID", "1,5");
    type(form, "What you know about it", "seen on the chain");
    submit(form);
    expect(toast.error).toHaveBeenCalledWith(expect.stringContaining("The amount"));
    expect(post).not.toHaveBeenCalled();

    type(form, "Amount in GRID", "300");
    post.mockRejectedValueOnce(new ApiError(409, "already_handled", "it is there")).mockResolvedValue({ id: 7 });
    submit(form);
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith("it is there"));
    type(form, "Wallet that sent it, if you know it", " aWallet ");
    money = [entry];
    submit(form);
    const card = await screen.findByTestId("money");
    for (const text of ["300 GRID", entry.transaction, entry.sender, entry.note, entry.noted_by, "Confirmed by the chainyes"]) expect(card).toHaveTextContent(text);
    expect(screen.getByRole("heading", { name: "Money that came to our wallet: 1 of 1 wait" })).toBeInTheDocument();
    const body = { transaction: "theSignature", sender: undefined, amount: "300000000000", reason: "seen on the chain" };
    expect(post.mock.calls).toEqual([
      ["/api/v1/admin/credit/money", body],
      ["/api/v1/admin/credit/money", { ...body, sender: "aWallet" }],
    ]);
    expect(within(screen.getByRole("form", { name: form })).getByLabelText("Amount in GRID")).toHaveValue("");
  });

  it("asks a person whether he has looked, when the chain has not confirmed it", async () => {
    await open();
    const form = "Write money down";
    const box = () => within(screen.getByRole("form", { name: form })).queryByRole("checkbox");
    type(form, "Signature of the transaction", "one");
    type(form, "Amount in GRID", "300");
    type(form, "What you know about it", "x");
    post.mockRejectedValue(new ApiError(409, "not_checked", "not checked: the chain gives no answer"));
    submit(form);
    await waitFor(() => expect(box()).toBeRequired());
    expect(box()).not.toBeChecked();
    expect(screen.getByText("The service has not checked: the chain gives no answer.")).toBeInTheDocument();

    // What he says holds for this transaction and this amount, not for the next.
    for (const [label, value] of [["Signature of the transaction", "two"], ["Amount in GRID", "400"]] as const) {
      fireEvent.click(box()!);
      type(form, label, value);
      expect(box()).toBeNull();
      submit(form);
      await waitFor(() => expect(box()).not.toBeChecked());
    }
    fireEvent.click(box()!);
    post.mockResolvedValue({ id: 7 });
    submit(form);
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith("400 GRID written down, once for this transaction."));
    expect(box()).toBeNull();
    expect(post.mock.calls.map(([, body]) => [body.transaction, body.amount, body.looked])).toEqual([
      ["one", "300000000000", undefined],
      ["two", "300000000000", undefined],
      ["two", "400000000000", undefined],
      ["two", "400000000000", true],
    ]);
  });

  it("asks nobody when the chain has denied it", async () => {
    await open();
    const form = "Write money down";
    type(form, "Signature of the transaction", "one");
    type(form, "Amount in GRID", "300");
    type(form, "What you know about it", "x");
    post.mockRejectedValue(new ApiError(409, "not_possible", "it brought 30 GRID"));
    submit(form);
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith("it brought 30 GRID"));
    expect(screen.queryByRole("checkbox")).toBeNull();
  });

  it("books money into the workspace that a person names", async () => {
    money = [entry, { ...entry, id: 8, sender: undefined, checked: false }];
    await open();
    const form = "Book 300 GRID, entry 7";
    await screen.findByRole("form", { name: form });
    expect(screen.getAllByTestId("money")[1]).toHaveTextContent("not known");
    expect(screen.getAllByTestId("money")[1]).toHaveTextContent("only who wrote it down has looked");
    type(form, "Workspace that gets the credit", ` ${WORKSPACE.toUpperCase()} `);
    type(form, "Reason", "he wrote to us");
    post.mockRejectedValueOnce(new ApiError(409, "already_handled", "it was already sent back")).mockResolvedValue({});
    submit(form);
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith("it was already sent back"));
    money = [];
    submit(form);
    await waitFor(() => expect(screen.queryByTestId("money")).toBeNull());
    expect(post.mock.calls[1]).toEqual(["/api/v1/admin/credit/money/7/book", { workspace_id: WORKSPACE, reason: "he wrote to us" }]);
  });

  it("closes money without credit, and says whether it goes back", async () => {
    money = [entry];
    await open();
    const form = "Close 300 GRID, entry 7";
    fireEvent.click(within(await screen.findByRole("form", { name: form })).getByLabelText("No"));
    type(form, "Reason", "a play");
    post.mockResolvedValue({});
    submit(form);
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith("Closed without credit."));
    fireEvent.click(within(screen.getByRole("form", { name: form })).getByLabelText(/^Yes/));
    submit(form);
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith(expect.stringContaining("Now send the money back by hand")));
    expect(post.mock.calls).toEqual([
      ["/api/v1/admin/credit/money/7/close", { sent_back: false, reason: "a play" }],
      ["/api/v1/admin/credit/money/7/close", { sent_back: true, reason: "a play" }],
    ]);
  });

  it("does not hide that the money cannot be read", async () => {
    const all = get.getMockImplementation()!;
    get.mockImplementation(async (path: string) => {
      if (path.endsWith("/money")) throw new Error("no answer");
      return all(path);
    });
    await open();
    expect(await screen.findByRole("alert")).toHaveTextContent("some may wait: no answer");
  });

  const receipt = {
    id: 7, state: "operator", text: "We know no top-up for it.", may_book: true, may_close: true, may_send_back: true, transfers: 1, receipt: true,
    credit: "30000000000", test: false, token: "USD", decimals: 2, amount: "240", payer_check: "clear", payer: "the wallet of the payer",
    transaction: "the transaction", received_at: now, ping_id: "rcpt_1", payment_id: "pay_1",
    reference: `ws_${WORKSPACE}`, workspace_id: WORKSPACE, topup_id: FROZEN, topup_known: false,
  };

  it("says nothing of payments while none waits", async () => {
    await open();
    expect(screen.queryByRole("region", { name: /Payments/ })).toBeNull();
  });

  it("shows a payment that is no credit with everything, and books it", async () => {
    receipts = [receipt];
    await open();
    const card = await screen.findByTestId("receipt");
    for (const text of [receipt.text, "2.4 USD", "Book 30 GRID once", "clear", receipt.payer, receipt.transaction, "rcpt_1", "pay_1", receipt.reference, WORKSPACE, `${FROZEN}, not known here`]) {
      expect(card).toHaveTextContent(text);
    }
    expect(card).not.toHaveTextContent("test payment");
    const form = "Book 30 GRID for 2.4 USD, entry 7 from Ping";
    expect(within(screen.getByRole("form", { name: form })).getByLabelText("Workspace that gets the credit")).toHaveValue(WORKSPACE);
    type(form, "Reason", "lost in a restore");
    post.mockRejectedValueOnce(new ApiError(409, "already_handled", "already booked")).mockResolvedValue({});
    submit(form);
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith("already booked"));
    receipts = [];
    submit(form);
    await waitFor(() => expect(screen.queryByTestId("receipt")).toBeNull());
    expect(post.mock.calls[1]).toEqual(["/api/v1/admin/credit/receipts/7/book", { workspace_id: WORKSPACE, reason: "lost in a restore" }]);
  });

  it("says that nobody was charged for a test payment", async () => {
    receipts = [{ ...receipt, test: true }];
    await open();
    expect(await screen.findByTestId("receipt")).toHaveTextContent("It is a test payment: nobody was charged.");
  });

  it("closes one without credit", async () => {
    receipts = [{ ...receipt, may_book: false }, { ...receipt, id: 8, state: "checking", may_book: false, may_close: false }];
    await open();
    await screen.findByText(/the payer is being checked/);
    expect(screen.queryByRole("form", { name: /Book/ })).toBeNull();
    expect(screen.queryByRole("form", { name: /Close.*entry 8/ })).toBeNull();
    const form = "Close 2.4 USD, entry 7 from Ping";
    fireEvent.click(within(screen.getByRole("form", { name: form })).getByLabelText("No"));
    type(form, "Reason", "a play");
    post.mockResolvedValue({});
    submit(form);
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith("Closed without credit."));
    fireEvent.click(within(screen.getByRole("form", { name: form })).getByLabelText(/^Yes/));
    submit(form);
    await waitFor(() => expect(post).toHaveBeenCalledTimes(2));
    expect(post.mock.calls).toEqual([
      ["/api/v1/admin/credit/receipts/7/close", { sent_back: false, transfers: 1, reason: "a play" }],
      ["/api/v1/admin/credit/receipts/7/close", { sent_back: true, transfers: 1, reason: "a play" }],
    ]);
  });

  it("shows many small transfers as one line, which nobody can send back from here", async () => {
    receipts = [{
      ...receipt, token: "GRID", decimals: 9, amount: "4500000000", transfers: 3000, day: "2026-12-25", receipt: false, may_book: false, may_send_back: false,
      transaction: undefined, payer: undefined, ping_id: "small 1",
    }];
    await open();
    const card = await screen.findByTestId("receipt");
    for (const text of ["4.5 GRID in 3,000 transfers", "2026-12-25", "look in our own wallet"]) expect(card).toHaveTextContent(text);
    expect(card).not.toHaveTextContent("small 1");
    expect(within(card).queryByRole("radio")).toBeNull();
    const form = "Close 4.5 GRID in 3,000 transfers, entry 7 from Ping";
    type(form, "Reason", "settled");
    post.mockResolvedValue({});
    submit(form);
    await waitFor(() => expect(post).toHaveBeenCalledWith("/api/v1/admin/credit/receipts/7/close", { sent_back: false, transfers: 3000, reason: "settled" }));
  });

  it("shows how many there are, and more of them", async () => {
    const first = get.getMockImplementation()!;
    get.mockImplementation(async (path: string) =>
      path.endsWith("?after=1.7%26x") ? { receipts: [{ ...receipt, id: 8 }], all: 2, next: "" }
      : path.endsWith("/receipts") ? { receipts: [receipt], all: 2, next: "1.7&x" }
      : first(path));
    await open();
    expect(await screen.findByText("Payments that are no credit yet (1 of 2)")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Show more" }));
    expect(await screen.findByText("Payments that are no credit yet (2 of 2)")).toBeInTheDocument();
    expect(screen.getAllByTestId("receipt")).toHaveLength(2);
    expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
  });

  it("does not hide that the payments cannot be read", async () => {
    const all = get.getMockImplementation()!;
    get.mockImplementation(async (path: string) => {
      if (path.endsWith("/receipts")) throw new Error("no answer");
      return all(path);
    });
    await open();
    expect(await screen.findByRole("alert")).toHaveTextContent("some may wait: no answer");
  });
});

describe("the alarms of the first page", () => {
  const alarms = [
    { id: 8, text: "Build b2 has no answer.", created_at: now },
    { id: 7, text: "Build b1 has no answer.", created_at: now, mailed_at: now },
  ];

  it("stay until they are closed", async () => {
    get.mockResolvedValueOnce({ alarms }).mockResolvedValue({ alarms: alarms.slice(1) });
    render(<Alarms />);
    const row = (await screen.findByText("Build b2 has no answer.")).closest("li")!;
    expect(row).toHaveTextContent("not mailed");
    expect(screen.getByText("Build b1 has no answer.").closest("li")).not.toHaveTextContent("not mailed");
    post.mockResolvedValue({});
    fireEvent.click(within(row).getByRole("button", { name: "Close" }));
    await waitFor(() => expect(screen.queryByText("Build b2 has no answer.")).toBeNull());
    expect(post).toHaveBeenCalledWith("/api/v1/admin/alarms/8/close", {});
    expect(screen.getByText("Build b1 has no answer.")).toBeInTheDocument();
  });

  it("are not said to be none when nobody knows", async () => {
    get.mockRejectedValue(new Error("billing-svc did not answer"));
    render(<Alarms />);
    expect(await screen.findByRole("alert")).toHaveTextContent("billing-svc did not answer");
    expect(screen.queryByText("No open alarms.")).toBeNull();
  });

  it("are none when there is none", async () => {
    get.mockResolvedValue({ alarms: [] });
    render(<Alarms />);
    expect(await screen.findByText("No open alarms.")).toBeInTheDocument();
  });
});
