/** One press invites a person or closes an alarm, and the pages look anew by themselves: nobody is met by a press for another. */
import "@testing-library/jest-dom/vitest";

import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import type { ComponentType } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { AskedPanel } from "@/components/asked/asked";
import { Today } from "@/components/today/today";
import { AGAIN } from "@/lib/look";
import { MOMENT } from "@/lib/use-settled";

// For the whole file, so that no question that comes late goes to a real address.
const { get, post } = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn() }));
vi.mock("@/lib/api", async (original) => ({ ...(await original<object>()), browserApi: () => ({ get, post }) }));
vi.mock("next/navigation", () => ({ useRouter: () => ({ push: vi.fn() }) }));

const at = (hours: number) => new Date(Date.now() - hours * 3_600_000).toISOString();
const wish = (name: string, hours: number, more: object = {}) => ({
  mail: `${name}@example.org`, what: "invitation", wants: "mac", asked_at: at(hours), invited: false, ...more,
});
const alarm = (id: number) => ({ id, text: `Number ${id} is late.`, created_at: at(1) });
const receipt = (id: number) => ({
  id, state: "operator", text: "We know no top-up for it.", may_book: true, may_close: true, may_send_back: false, transfers: 1, receipt: true,
  credit: "30000000000", test: false, token: "USD", decimals: 2, amount: `${id}00`, payer_check: "clear", received_at: at(1), ping_id: `rcpt_${id}`,
  payment_id: `pay_${id}`, reference: "", workspace_id: "2222abcd-2222-4222-8222-222222222222", topup_known: false,
});
const mac = (n: number, buildCheck: object = { askedAt: at(n) }) => ({
  id: { value: `${n}1111111-0000-4000-8000-000000000001` }, ownerUserId: { value: "9" }, displayName: `Mac ${n}`, buildCheck,
});

let wishes: ReturnType<typeof wish>[];
let alarms: object[];
let macs: object[];
let receipts: { id: number }[];
let next: string;
/** Every row is this high in a browser, and 300 more with something open in it: jsdom draws nothing. */
let height: number;
/** The page of the test that runs now, and its last step. */
let current: symbol | null = null;
let step: Promise<unknown> = Promise.resolve();

beforeEach(() => {
  vi.useFakeTimers();
  [wishes, alarms, macs, height] = [["ann", "bob", "cid"].map((name, i) => wish(name, i + 1)), [], [], 120];
  [receipts, next] = [[], ""];
  vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
    return new DOMRect(0, 0, 300, this.querySelector("details[open]") ? height + 300 : height);
  });
  get.mockImplementation(async (path: string) => {
    if (path.endsWith("/wishes")) return { wishes, all: wishes.length };
    if (path.endsWith("/alarms")) return { alarms };
    if (path.endsWith("/receipts")) return { receipts, all: next ? 150 : receipts.length, next };
    if (path.endsWith("/money")) return { money: [], all: 0 };
    if (path.endsWith("/programs")) return { machines: [] };
    if (path.endsWith("/requests")) return { requests: [] };
    if (path.includes("/misuse")) return { reports: [] };
    return { accounts: [], open_holds: [] };
  });
  post.mockImplementation(async (path: string, body: { mail: string }) => {
    if (path.endsWith("/providers/list")) return { providers: macs };
    if (path.endsWith("/invite")) wishes = wishes.map((w) => (w.mail === body.mail ? { ...w, invited: true } : w));
    if (path.endsWith("/forget")) wishes = wishes.filter((w) => w.mail !== body.mail);
    if (path.endsWith("/book")) receipts = receipts.filter((r) => !path.includes(`/${r.id}/`));
    if (path.endsWith("/close")) alarms = alarms.filter((a) => !path.includes(`/${(a as { id: number }).id}/`));
    return undefined;
  });
});
afterEach(async () => {
  current = null;
  // A test that was cut stands in the middle of a step. React needs the end of it, or it draws the next tests only in part.
  await step.catch(() => {});
  cleanup();
  vi.clearAllTimers();
  vi.useRealTimers();
  vi.restoreAllMocks();
  for (const f of [get, post]) f.mockReset();
});

/**
 * Opens a page, and gives the steps that move its clock. The clock is not real, so each is one step however long it is.
 * A test that is cut at its limit goes on by itself up to its next step. There it ends: it would move the clock of the
 * next test, and press its buttons.
 */
async function open(Page: ComponentType) {
  const mine = (current = Symbol());
  const began = Date.now();
  const mayGoOn = () => {
    if (mine !== current) throw new Error("this test was cut");
  };
  /** What is drawn at the end of a step starts its own clocks for the next one. */
  const pass = async (ms: number) => {
    mayGoOn();
    step = Promise.resolve(act(() => vi.advanceTimersByTimeAsync(ms)));
    await step;
    mayGoOn();
  };
  /** Until what has moved has stood there for its moment. */
  const settle = async () => {
    await pass(50);
    await pass(MOMENT);
  };
  /** Right after the page has looked again. After an answer it leaves one out: that has looked already. */
  const look = async () => {
    await pass(AGAIN - ((Date.now() - began) % AGAIN));
    await pass(50);
  };
  render(<Page />);
  await settle();
  return { pass, settle, look };
}
const invited = () => post.mock.calls.filter(([path]) => path.endsWith("/invite")).map(([, body]) => body.mail.split("@")[0]);
const button = (name: string) => screen.getByRole("button", { name });
/** The rows that have an address, from the top to the bottom, each with what can be pressed there. */
const rows = () =>
  screen
    .getAllByRole("listitem")
    .filter((li) => li.textContent!.includes("@"))
    .map((li) => `${/\w+(?=@)/.exec(li.textContent!)![0]}${within(li).queryByRole("button", { name: /^Invite/ }) ? "" : " done"}`);
/** Where a finger is, without looking: the same place of the list, whatever stands there now. */
function press(place: number) {
  const li = screen.getAllByRole("listitem").filter((li) => li.textContent!.includes("@"))[place]!;
  fireEvent.click(li.querySelector("button") ?? li.querySelector("a") ?? li);
}

describe.each([
  ["Today", Today],
  ["the page of all who asked", AskedPanel],
])("%s", (_, Page) => {
  it("invites one person with a double press, and leaves the row in its place", async () => {
    const { pass, settle } = await open(Page);
    for (const gap of [150, 400, 900]) {
      const [name, place] = { 150: ["bob", 1], 400: ["ann", 0], 900: ["cid", 2] }[gap] as [string, number];
      fireEvent.click(button(`Invite ${name}@example.org`));
      await pass(50);
      await pass(gap - 50);
      press(place);
      await settle();
      expect(invited().at(-1)).toBe(name);
    }
    expect(invited()).toEqual(["bob", "ann", "cid"]);
    expect(rows()).toEqual(["ann done", "bob done", "cid done"]);
    expect(screen.getAllByText(/Can sign in now/)).toHaveLength(3);
  });

  it("keeps the height of the row, so that the next one can be invited at once", async () => {
    const { pass } = await open(Page);
    fireEvent.click(button("Invite ann@example.org"));
    await pass(50);
    expect(screen.getByText("ann@example.org").closest("li")).toHaveStyle({ minHeight: "120px" });
    fireEvent.click(button("Invite bob@example.org"));
    await pass(50);
    expect(invited()).toEqual(["ann", "bob"]);
  });

  it("puts nobody new under a finger that is on its way", async () => {
    const { pass, settle, look } = await open(Page);
    wishes = [wish("stranger", 0), ...wishes];
    await look();
    expect(rows()).toEqual(["ann", "bob", "cid"]);
    press(1);
    await pass(50);
    expect(invited()).toEqual(["bob"]);

    // Whoever wants to see it sees it, and nothing takes a press before it has stood there for a moment.
    fireEvent.click(button("One more has come. Show it"));
    expect(rows()).toEqual(["stranger", "ann", "cid", "bob done"]);
    expect(document.activeElement).toHaveTextContent("stranger@example.org");
    press(0);
    await settle();
    expect(invited()).toEqual(["bob"]);
    expect(screen.queryByRole("button", { name: /Show/ })).toBeNull();
    press(0);
    await pass(50);
    expect(invited()).toEqual(["bob", "stranger"]);
  });

  it("leaves a row in its place that somebody else has answered", async () => {
    const { look } = await open(Page);
    wishes = [{ ...wishes[0]!, invited: true }, wishes[1]!, wishes[2]!];
    await look();
    expect(rows()).toEqual(["ann done", "bob", "cid"]);
    expect(screen.getByRole("status")).toHaveTextContent("ann@example.org Can sign in now.");
    expect(screen.getByRole("status")).not.toHaveFocus();
  });
});

describe("Today", () => {
  it("takes in by itself what comes while nothing waits", async () => {
    wishes = [];
    const { look } = await open(Today);
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Nothing needs you.");
    alarms = [alarm(1)];
    await look();
    expect(screen.getByTestId("alarm")).toHaveTextContent("Number 1 is late.");
    expect(screen.queryByRole("button", { name: /Show/ })).toBeNull();
  });

  it("moves nothing for an alarm that comes, which would push all below it down", async () => {
    const { look } = await open(Today);
    alarms = [alarm(1), alarm(2)];
    macs = [mac(1)];
    await look();
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Four things need you.");
    expect(screen.queryByTestId("alarm")).toBeNull();
    expect(screen.queryByTestId("new-mac")).toBeNull();
    expect(screen.getAllByText("What has come is not shown yet.")).toHaveLength(2);
    expect(screen.queryByText("No alarm, and no money that waits.")).toBeNull();
    fireEvent.click(button("Three more have come. Show them"));
    expect(screen.getAllByTestId("alarm")).toHaveLength(2);
    expect(screen.getByTestId("new-mac")).toBeInTheDocument();
    expect(document.activeElement).toBe(screen.getAllByTestId("alarm")[0]);
  });

  it("closes one alarm with a double press, and leaves the others where they are", async () => {
    alarms = [alarm(3), alarm(2), alarm(1)];
    const { pass, look } = await open(Today);
    const cards = () => [...document.querySelectorAll(".case")].map((li) => /Number \d|Closed/.exec(li.textContent!)![0]);
    fireEvent.click(button("Close alarm 2"));
    await pass(200);
    expect(cards()).toEqual(["Number 3", "Closed", "Number 1"]);
    fireEvent.click(document.querySelectorAll(".case")[1]!);
    alarms = [alarm(4), ...alarms.slice(1)];
    await look();
    await look();
    // Number 3 was closed by somebody else, and number 4 waits to be shown.
    expect(document.querySelectorAll(".case")[0]).toHaveTextContent("Somebody has closed it already");
    expect(post.mock.calls.filter(([path]) => path.endsWith("/close"))).toHaveLength(1);
    expect(button("One more has come. Show it")).toBeInTheDocument();
  });

  it("leaves a Mac in its place that somebody else has let work", async () => {
    macs = [mac(2), mac(1)];
    const { look } = await open(Today);
    macs = [mac(2, { checked: true }), mac(1)];
    await look();
    const [first, second] = [...document.querySelectorAll(".case")];
    expect(first).toHaveTextContent("Mac 2 may work: somebody has said yes already.");
    expect(within(second as HTMLElement).getByRole("button", { name: "Let it work : Mac 1" })).toBeInTheDocument();
  });

  it("takes no press for a moment where something has to move", async () => {
    const { pass } = await open(Today);
    // The line is higher than the row was, as with a very large type.
    fireEvent.click(button("Invite ann@example.org"));
    height = 200;
    await pass(50);
    press(1);
    await pass(300);
    expect(invited()).toEqual(["ann"]);
    await pass(MOMENT);
    press(1);
    await pass(50);
    expect(invited()).toEqual(["ann", "bob"]);
  });
});

describe("the rare ways in which a press could meet somebody else", () => {
  /** Right after something has moved, and once more when it has stood there for a moment. */
  async function onlyTheSecondPressCounts({ pass, settle }: Awaited<ReturnType<typeof open>>, name: string) {
    const before = invited();
    press(name);
    await pass(50);
    expect(invited()).toEqual(before);
    await settle();
    press(name);
    await pass(50);
    expect(invited()).toEqual([...before, name]);
  }
  const press = (name: string) => fireEvent.click(button(`Invite ${name}@example.org`));

  it("Today shows the next who ask, also when all that stand there are answered", async () => {
    wishes = ["a", "b", "c", "d", "e", "f", "g", "h"].map((name, i) => wish(name, i + 1));
    const page = await open(Today);
    for (const name of ["a", "b", "c", "d", "e", "f"]) {
      press(name);
      await page.pass(100);
    }
    expect(invited()).toHaveLength(6);
    expect(screen.queryByRole("button", { name: /^Invite/ })).toBeNull();
    expect(screen.getByRole("link", { name: "Two people ask to come in" })).toBeInTheDocument();
    fireEvent.click(button("Show more who ask"));
    expect(document.activeElement).toHaveTextContent("g@example.org");
    expect(rows().slice(0, 3)).toEqual(["g", "h", "a done"]);
    expect(screen.queryByRole("button", { name: "Show more who ask" })).toBeNull();
    await onlyTheSecondPressCounts(page, "g");
  });

  it("shows more also while the first ones still wait, and leaves them where they are", async () => {
    wishes = ["a", "b", "c", "d", "e", "f", "g"].map((name, i) => wish(name, i + 1));
    await open(Today);
    expect(screen.getByRole("link", { name: "All 7 who ask" })).toBeInTheDocument();
    fireEvent.click(button("Show more who ask"));
    expect(rows()).toEqual(["a", "b", "c", "d", "e", "f", "g"]);
  });

  it("a payment is booked right after its question was opened, and all below it comes up", async () => {
    receipts = [receipt(1), receipt(2)];
    const page = await open(Today);
    const form = screen.getAllByRole("form", { name: /^Put 30 GRID into a balance/, hidden: true })[0]!;
    form.closest("details")!.open = true;
    await page.pass(200);
    fireEvent.change(within(form).getByLabelText("Why, for our record"), { target: { value: "it was lost" } });
    fireEvent.submit(form);
    await page.pass(50);
    expect(screen.getByText("30 GRID put into the balance.").closest("li")!.style.minHeight).toBe("");
    await onlyTheSecondPressCounts(page, "bob");
  });

  it("the button that lies over the page goes by itself", async () => {
    const page = await open(Today);
    wishes = [wish("stranger", 0), ...wishes];
    await page.look();
    expect(button("One more has come. Show it")).toBeInTheDocument();
    wishes = wishes.slice(1);
    await page.look();
    expect(screen.queryByText(/has come/)).toBeNull();
    await onlyTheSecondPressCounts(page, "bob");
  });

  it("an open question goes, because somebody else has invited that person", async () => {
    const page = await open(AskedPanel);
    fireEvent.click(button("Delete ann@example.org"));
    await page.settle();
    expect(document.querySelector("dialog[open]")).not.toBeNull();
    wishes = wishes.map((w) => (w.mail.startsWith("ann") ? { ...w, invited: true } : w));
    await page.look();
    expect(document.querySelector("dialog[open]")).toBeNull();
    await onlyTheSecondPressCounts(page, "bob");
  });
});

it("does not say that a payment is settled which only stands on the next page now", async () => {
  [receipts, next] = [[receipt(1), receipt(2)], "x"];
  const { look } = await open(Today);
  receipts = [receipt(3), receipt(1)];
  await look();
  expect(screen.getByText("2 USD through Ping: it does not stand in this part of the list any more.")).toBeInTheDocument();
  // Without a next page it is.
  next = "";
  await look();
  expect(screen.getByText("2 USD through Ping: it does not wait any more.")).toBeInTheDocument();
});
