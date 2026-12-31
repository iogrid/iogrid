/** Money that waits for one of us, and the alarms: what stands on Today under "Before people notice". */
import "@testing-library/jest-dom/vitest";

import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { toast } from "sonner";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Alarms, ALARMS, useAlarms } from "@/components/money/alarms";
import { Receipts, RECEIPTS, useReceipts } from "@/components/money/receipts";
import { MONEY, useWaitingMoney, WaitingMoney, WriteDown } from "@/components/money/waiting-money";
import { Steady, useStanding } from "@/components/standing";
import * as api from "@/lib/api";
import { ApiError, type ApiClient } from "@/lib/api";

// A press that comes at once is taken: nobody waits a second here (lib/use-settled.ts).
vi.mock("@/lib/use-settled", () => ({ useSettled: () => true }));

const WORKSPACE = "2222abcd-2222-4222-8222-222222222222";
const ORDER = "33333333-3333-4333-8333-333333333333";
const now = new Date().toISOString();

const get = vi.fn();
const post = vi.fn();
beforeEach(() => {
  vi.spyOn(api, "browserApi").mockReturnValue({ get, post } as unknown as ApiClient);
  for (const kind of ["error", "success", "info"] as const) vi.spyOn(toast, kind);
});
afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  get.mockReset();
  post.mockReset();
});

const type = (form: string, label: string, value: string) =>
  fireEvent.change(within(screen.getByRole("form", { name: form, hidden: true })).getByLabelText(label), { target: { value } });
const submit = (form: string) => fireEvent.submit(screen.getByRole("form", { name: form, hidden: true }));

function Lists() {
  const { look, more } = useReceipts();
  const receipts = useStanding(look, RECEIPTS);
  const money = useWaitingMoney();
  const waiting = useStanding(money, MONEY);
  return (
    <>
      <Receipts list={receipts} more={more} now={Date.now()} />
      <WaitingMoney list={waiting} now={Date.now()} />
      <WriteDown onDone={() => void money.again()} />
    </>
  );
}
const Page = () => (
  <Steady>
    <Lists />
  </Steady>
);

describe("money that is in no balance", () => {
  let money: object[];
  let receipts: object[];
  let next: string;
  beforeEach(() => {
    [money, receipts, next] = [[], [], ""];
    get.mockImplementation(async (path: string) =>
      path.endsWith("/money") ? { money, all: money.length } : { receipts, all: receipts.length, next });
  });

  async function open() {
    render(<Page />);
    await waitFor(() => expect(get).toHaveBeenCalledTimes(2));
  }

  /** As the ledger does it: what was ended does not wait any more, so the look after it does not have it. */
  const ledgerEnds = () =>
    post.mockImplementation(async (path: string) => {
      const others = (all: object[]) => all.filter((one) => !path.endsWith(`/${(one as { id: number }).id}/close`));
      [money, receipts] = [others(money), others(receipts)];
      return {};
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
    type(form, "How many GRID", "1,5");
    type(form, "What you know about it", "seen on the chain");
    submit(form);
    expect(screen.getByRole("alert")).toHaveTextContent("The amount is a number of GRID above 0");
    expect(post).not.toHaveBeenCalled();

    type(form, "How many GRID", "300");
    post.mockRejectedValueOnce(new ApiError(409, "already_handled", "it is there")).mockResolvedValue({ id: 7 });
    submit(form);
    await waitFor(() => expect(toast.info).toHaveBeenCalledWith("Somebody has done it already: it is there"));
    type(form, "Wallet that sent it, if you know it", " aWallet ");
    money = [entry];
    submit(form);
    const card = await screen.findByTestId("money");
    for (const text of ["300 GRID", entry.transaction, entry.sender, entry.note, entry.noted_by, "Confirmed by the chainyes"]) expect(card).toHaveTextContent(text);
    expect(within(card).getByRole("heading", { name: "300 GRID came to our wallet, and are in no balance" })).toBeInTheDocument();
    const body = { transaction: "theSignature", sender: undefined, amount: "300000000000", reason: "seen on the chain" };
    expect(post.mock.calls).toEqual([
      ["/api/v1/admin/credit/money", body],
      ["/api/v1/admin/credit/money", { ...body, sender: "aWallet" }],
    ]);
    expect(within(screen.getByRole("form", { name: form, hidden: true })).getByLabelText("How many GRID")).toHaveValue("");
  });

  it("asks whether somebody has looked, when the chain has not confirmed it", async () => {
    await open();
    const form = "Write money down";
    const box = () => within(screen.getByRole("form", { name: form, hidden: true })).queryByRole("checkbox");
    type(form, "Signature of the transaction", "one");
    type(form, "How many GRID", "300");
    type(form, "What you know about it", "x");
    post.mockRejectedValue(new ApiError(409, "not_checked", "not checked: the chain gives no answer"));
    submit(form);
    await waitFor(() => expect(box()).toBeRequired());
    expect(box()).not.toBeChecked();
    expect(screen.getByText("The service has not checked: the chain gives no answer.")).toBeInTheDocument();

    // What was said holds for this transaction and this amount, not for the next.
    for (const [label, value] of [["Signature of the transaction", "two"], ["How many GRID", "400"]] as const) {
      fireEvent.click(box()!);
      type(form, label, value);
      expect(box()).toBeNull();
      submit(form);
      await waitFor(() => expect(box()).not.toBeChecked());
    }
    fireEvent.click(box()!);
    post.mockResolvedValue({ id: 7 });
    submit(form);
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith("400 GRID written down, once for this transaction. It waits on Today for a decision."));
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
    type(form, "How many GRID", "300");
    type(form, "What you know about it", "x");
    post.mockRejectedValue(new ApiError(409, "not_possible", "it brought 30 GRID"));
    submit(form);
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith("it brought 30 GRID"));
    expect(screen.queryByRole("checkbox")).toBeNull();
  });

  it("books money into the workspace that a person names", async () => {
    money = [entry, { ...entry, id: 8, sender: undefined, checked: false }];
    await open();
    const form = "Put 300 GRID into a balance, for 300 GRID, entry 7";
    await screen.findByRole("form", { name: form, hidden: true });
    expect(screen.getAllByTestId("money")[1]).toHaveTextContent("not known");
    expect(screen.getAllByTestId("money")[1]).toHaveTextContent("only who wrote it down has looked");
    type(form, "The number of the balance", ` ${WORKSPACE.toUpperCase()} `);
    type(form, "Why, for our record", "a letter came");
    post.mockRejectedValueOnce(new ApiError(409, "already_handled", "it was already sent back")).mockResolvedValue({});
    submit(form);
    await waitFor(() => expect(toast.info).toHaveBeenCalledWith("Somebody has done it already: it was already sent back"));
    money = [];
    submit(form);
    await waitFor(() => expect(screen.queryByTestId("money")).toBeNull());
    expect(post.mock.calls[1]).toEqual(["/api/v1/admin/credit/money/7/book", { workspace_id: WORKSPACE, reason: "a letter came" }]);
  });

  it("closes money without credit, and says whether it goes back", async () => {
    money = [entry, { ...entry, id: 8 }];
    await open();
    const form = "End 300 GRID, entry 7 without GRID";
    const other = "End 300 GRID, entry 8 without GRID";
    fireEvent.click(within(await screen.findByRole("form", { name: form, hidden: true })).getByLabelText("No"));
    type(form, "Why, for our record", "a play");
    ledgerEnds();
    submit(form);
    await waitFor(() => expect(screen.getByText("Ended without GRID.")).toBeInTheDocument());
    // It is done, so nobody can do it a second time from here.
    expect(screen.queryByRole("form", { name: form, hidden: true })).toBeNull();
    fireEvent.click(within(screen.getByRole("form", { name: other, hidden: true })).getByLabelText(/^Yes/));
    type(other, "Why, for our record", "not ours");
    submit(other);
    await waitFor(() => expect(screen.getByText("Ended. Now send 300 GRID to the wallet of a customer, by hand and once.")).toBeInTheDocument());
    expect(post.mock.calls).toEqual([
      ["/api/v1/admin/credit/money/7/close", { sent_back: false, reason: "a play" }],
      ["/api/v1/admin/credit/money/8/close", { sent_back: true, reason: "not ours" }],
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
    reference: `ws_${WORKSPACE}`, workspace_id: WORKSPACE, topup_id: ORDER, topup_known: false,
  };

  it("says nothing of payments while none waits", async () => {
    await open();
    expect(screen.queryByRole("list")).toBeNull();
  });

  it("shows a payment that is no credit with everything, and books it", async () => {
    receipts = [receipt];
    await open();
    const card = await screen.findByTestId("receipt");
    for (const text of [receipt.text, "2.4 USD", "Put 30 GRID into it, once", "clear", receipt.payer, receipt.transaction, "rcpt_1", "pay_1", receipt.reference, WORKSPACE, `${ORDER}, not known here`]) {
      expect(card).toHaveTextContent(text);
    }
    expect(card).not.toHaveTextContent("test payment");
    const form = "Put 30 GRID into a balance, for 2.4 USD, entry 7 from Ping";
    expect(within(screen.getByRole("form", { name: form, hidden: true })).getByLabelText("The number of the balance")).toHaveValue(WORKSPACE);
    type(form, "Why, for our record", "lost in a restore");
    post.mockRejectedValueOnce(new ApiError(409, "already_handled", "already booked")).mockResolvedValue({});
    submit(form);
    await waitFor(() => expect(toast.info).toHaveBeenCalledWith("Somebody has done it already: already booked"));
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
    receipts = [
      { ...receipt, may_book: false },
      { ...receipt, id: 8, state: "checking", may_book: false, may_close: false },
      { ...receipt, id: 9, may_book: false },
    ];
    await open();
    await screen.findByText(/The payer is being checked/);
    expect(screen.queryByRole("form", { name: /^Put/, hidden: true })).toBeNull();
    expect(screen.queryByRole("form", { name: /entry 8/, hidden: true })).toBeNull();
    const form = "End 2.4 USD, entry 7 from Ping without GRID";
    const other = "End 2.4 USD, entry 9 from Ping without GRID";
    fireEvent.click(within(screen.getByRole("form", { name: form, hidden: true })).getByLabelText("No"));
    type(form, "Why, for our record", "a play");
    ledgerEnds();
    submit(form);
    await waitFor(() => expect(screen.getByText("Ended without GRID.")).toBeInTheDocument());
    fireEvent.click(within(screen.getByRole("form", { name: other, hidden: true })).getByLabelText(/^Yes/));
    type(other, "Why, for our record", "not ours");
    submit(other);
    await waitFor(() => expect(post).toHaveBeenCalledTimes(2));
    expect(post.mock.calls).toEqual([
      ["/api/v1/admin/credit/receipts/7/close", { sent_back: false, transfers: 1, reason: "a play" }],
      ["/api/v1/admin/credit/receipts/9/close", { sent_back: true, transfers: 1, reason: "not ours" }],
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
    const form = "End 4.5 GRID in 3,000 transfers, entry 7 from Ping without GRID";
    type(form, "Why, for our record", "settled");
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
    expect(await screen.findByText("1 of 2 payments")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Show more" }));
    await waitFor(() => expect(screen.getAllByTestId("receipt")).toHaveLength(2));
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

const TheAlarms = () => <Alarms list={useStanding(useAlarms(), ALARMS)} now={Date.now()} />;
const AllAlarms = () => (
  <Steady>
    <TheAlarms />
  </Steady>
);

describe("the alarms of the first page", () => {
  const alarms = [
    { id: 8, text: "Build b2 has no answer.", created_at: now },
    { id: 7, text: "Build b1 has no answer.", created_at: now, mailed_at: now },
  ];

  it("stay until they are closed", async () => {
    get.mockResolvedValueOnce({ alarms }).mockResolvedValue({ alarms: alarms.slice(1) });
    render(<AllAlarms />);
    const row = (await screen.findByText("Build b2 has no answer.")).closest("li")!;
    expect(row).toHaveTextContent("not mailed");
    expect(screen.getByText("Build b1 has no answer.").closest("li")).not.toHaveTextContent("not mailed");
    post.mockResolvedValue({});
    fireEvent.click(within(row).getByRole("button", { name: "Close alarm 8" }));
    await waitFor(() => expect(screen.queryByText("Build b2 has no answer.")).toBeNull());
    expect(post).toHaveBeenCalledWith("/api/v1/admin/alarms/8/close", {});
    expect(screen.getByText("Build b1 has no answer.")).toBeInTheDocument();
  });

  it("give the GRID of a build back, and close with that", async () => {
    const build = "0123456789abcdef0123456789abcdef";
    const old = { id: 9, kind: "old_hold", reference: build, text: "Build b9 holds credit.", created_at: now };
    get.mockResolvedValueOnce({ alarms: [old, ...alarms] }).mockResolvedValue({ alarms });
    render(<AllAlarms />);
    fireEvent.click(await screen.findByRole("button", { name: "Give the GRID back" }));
    expect(post).not.toHaveBeenCalled();
    const form = "Give the GRID of a build back";
    expect(screen.getByRole("dialog")).toHaveTextContent(`The alarm is closed with it.Build ${build}`);
    type(form, "Why, for our record", " it ended long ago ");
    post.mockResolvedValue({ charged: "6000000000", refunded_amount: "5500000000" });
    submit(form);
    await waitFor(() => expect(screen.getByText("5.5 GRID given back, once for this build.")).toBeInTheDocument());
    expect(post.mock.calls).toEqual([
      [`/api/v1/admin/credit/holds/${build}/refund`, { reason: "it ended long ago" }],
      ["/api/v1/admin/alarms/9/close", {}],
    ]);
    await waitFor(() => expect(screen.queryByText("Build b9 holds credit.")).toBeNull());
  });

  it("keep a reason for its own build, and say when the GRID are back and the alarm is still open", async () => {
    const [a, b] = ["a", "b"].map((letter) => letter.repeat(32)) as [string, string];
    get.mockResolvedValue({ alarms: [a, b].map((reference, id) => ({ id, kind: "old_hold", reference, text: `Build ${reference}.`, created_at: now })) });
    render(<AllAlarms />);
    const back = await screen.findAllByRole("button", { name: "Give the GRID back" });
    const form = "Give the GRID of a build back";
    const why = () => within(screen.getByRole("form", { name: form })).getByLabelText("Why, for our record");
    fireEvent.click(back[0]!);
    type(form, "Why, for our record", "it ended long ago");
    fireEvent.click(screen.getByRole("button", { name: "Not now" }));
    fireEvent.click(back[1]!);
    expect(screen.getByRole("dialog")).toHaveTextContent(`Build ${b}`);
    expect(why()).toHaveValue("");
    fireEvent.click(screen.getByRole("button", { name: "Not now" }));
    fireEvent.click(back[0]!);
    type(form, "Why, for our record", "our store was away");
    post.mockResolvedValueOnce({ charged: "6000000000" }).mockRejectedValueOnce(new Error("no answer"));
    submit(form);
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith("6 GRID given back, once for this build. But the alarm is still open: no answer"));
    expect(screen.getAllByTestId("alarm")).toHaveLength(2);
  });

  it("are not said to be none when nobody knows", async () => {
    get.mockRejectedValue(new Error("billing-svc did not answer"));
    render(<AllAlarms />);
    expect(await screen.findByRole("alert")).toHaveTextContent("billing-svc did not answer");
  });
});
