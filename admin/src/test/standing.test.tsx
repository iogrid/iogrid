/** One press invites a person or closes an alarm, and the pages look anew by themselves: nobody is met by a press for another. */
import "@testing-library/jest-dom/vitest";

import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { AskedPanel } from "@/components/asked/asked";
import { Today } from "@/components/today/today";
import * as api from "@/lib/api";
import type { ApiClient } from "@/lib/api";

vi.mock("next/navigation", () => ({ useRouter: () => ({ push: vi.fn() }) }));

const at = (hours: number) => new Date(Date.now() - hours * 3_600_000).toISOString();
const wish = (name: string, hours: number, more: object = {}) => ({
  mail: `${name}@example.org`, what: "invitation", wants: "mac", asked_at: at(hours), invited: false, ...more,
});
const alarm = (id: number) => ({ id, text: `Number ${id} is late.`, created_at: at(1) });
const mac = (n: number, buildCheck: object = { askedAt: at(n) }) => ({
  id: { value: `${n}1111111-0000-4000-8000-000000000001` }, ownerUserId: { value: "9" }, displayName: `Mac ${n}`, buildCheck,
});

let wishes: ReturnType<typeof wish>[];
let alarms: object[];
let macs: object[];
const post = vi.fn();
/** Every row is this high in a browser: jsdom draws nothing. */
let height: number;

beforeEach(() => {
  vi.useFakeTimers();
  [wishes, alarms, macs, height] = [["ann", "bob", "cid"].map((name, i) => wish(name, i + 1)), [], [], 120];
  vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockImplementation(() => height);
  const get = async (path: string) => {
    if (path.endsWith("/wishes")) return { wishes, all: wishes.length };
    if (path.endsWith("/alarms")) return { alarms };
    if (path.endsWith("/receipts")) return { receipts: [], all: 0, next: "" };
    if (path.endsWith("/money")) return { money: [], all: 0 };
    if (path.endsWith("/programs")) return { machines: [] };
    return { accounts: [], open_holds: [] };
  };
  post.mockImplementation(async (path: string, body: { mail: string }) => {
    if (path.endsWith("/providers/list")) return { providers: macs };
    if (path.endsWith("/invite")) wishes = wishes.map((w) => (w.mail === body.mail ? { ...w, invited: true } : w));
    if (path.endsWith("/forget")) wishes = wishes.filter((w) => w.mail !== body.mail);
    if (path.endsWith("/close")) alarms = alarms.filter((a) => !path.includes(`/${(a as { id: number }).id}/`));
    return undefined;
  });
  vi.spyOn(api, "browserApi").mockReturnValue({ get, post } as unknown as ApiClient);
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.restoreAllMocks();
  post.mockReset();
});

/** In steps: what is drawn in one of them starts its own clocks for the next. */
async function pass(ms: number) {
  const step = ms > 5_000 ? 500 : 50;
  for (let left = ms; left > 0; left -= step) await act(() => vi.advanceTimersByTimeAsync(Math.min(step, left)));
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
  async function open() {
    render(<Page />);
    await pass(1_100);
  }

  it("invites one person with a double press, and leaves the row in its place", async () => {
    await open();
    for (const gap of [150, 400, 900]) {
      const [name, place] = { 150: ["bob", 1], 400: ["ann", 0], 900: ["cid", 2] }[gap] as [string, number];
      fireEvent.click(button(`Invite ${name}@example.org`));
      await pass(gap);
      press(place);
      await pass(1_100);
      expect(invited().at(-1)).toBe(name);
    }
    expect(invited()).toEqual(["bob", "ann", "cid"]);
    expect(rows()).toEqual(["ann done", "bob done", "cid done"]);
    expect(screen.getAllByText(/can sign in now with this address/)).toHaveLength(3);
  });

  it("keeps the height of the row, so that the next one can be invited at once", async () => {
    await open();
    fireEvent.click(button("Invite ann@example.org"));
    await pass(50);
    expect(screen.getByText(/ann@example.org can sign in/).closest("li")).toHaveStyle({ minHeight: "120px" });
    fireEvent.click(button("Invite bob@example.org"));
    await pass(50);
    expect(invited()).toEqual(["ann", "bob"]);
  });

  it("puts nobody new under a finger that is on its way", async () => {
    await open();
    wishes = [wish("stranger", 0), ...wishes];
    await pass(30_000);
    expect(rows()).toEqual(["ann", "bob", "cid"]);
    press(1);
    await pass(50);
    expect(invited()).toEqual(["bob"]);

    // Whoever wants to see it sees it, and nothing takes a press before it has stood there for a moment.
    fireEvent.click(button("One more has come. Show it"));
    expect(rows()).toEqual(["stranger", "ann", "cid", "bob done"]);
    expect(document.activeElement).toHaveTextContent("stranger@example.org");
    press(0);
    await pass(1_100);
    expect(invited()).toEqual(["bob"]);
    expect(screen.queryByRole("button", { name: /Show/ })).toBeNull();
    press(0);
    await pass(50);
    expect(invited()).toEqual(["bob", "stranger"]);
  });

  it("leaves a row in its place that somebody else has answered", async () => {
    await open();
    wishes = [{ ...wishes[0]!, invited: true }, wishes[1]!, wishes[2]!];
    await pass(30_000);
    expect(rows()).toEqual(["ann done", "bob", "cid"]);
    expect(screen.getByRole("status")).toHaveTextContent("ann@example.org can sign in now with this address.");
    expect(screen.getByRole("status")).not.toHaveFocus();
  });
});

describe("Today", () => {
  it("takes in by itself what comes while nothing waits", async () => {
    wishes = [];
    render(<Today />);
    await pass(1_100);
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Nothing needs you.");
    alarms = [alarm(1)];
    await pass(30_000);
    expect(screen.getByTestId("alarm")).toHaveTextContent("Number 1 is late.");
    expect(screen.queryByRole("button", { name: /Show/ })).toBeNull();
  });

  it("moves nothing for an alarm that comes, which would push all below it down", async () => {
    render(<Today />);
    await pass(1_100);
    alarms = [alarm(1), alarm(2)];
    macs = [mac(1)];
    await pass(30_000);
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Four things need you.");
    expect(screen.queryByTestId("alarm")).toBeNull();
    expect(screen.queryByTestId("new-mac")).toBeNull();
    expect(screen.getByText("No alarm, and no money that waits.")).toBeInTheDocument();
    fireEvent.click(button("Three more have come. Show them"));
    expect(screen.getAllByTestId("alarm")).toHaveLength(2);
    expect(screen.getByTestId("new-mac")).toBeInTheDocument();
    expect(document.activeElement).toBe(screen.getAllByTestId("alarm")[0]);
  });

  it("closes one alarm with a double press, and leaves the others where they are", async () => {
    alarms = [alarm(3), alarm(2), alarm(1)];
    render(<Today />);
    await pass(1_100);
    const cards = () => [...document.querySelectorAll(".case")].map((li) => /Number \d|Closed/.exec(li.textContent!)![0]);
    fireEvent.click(button("Close alarm 2"));
    await pass(200);
    expect(cards()).toEqual(["Number 3", "Closed", "Number 1"]);
    fireEvent.click(document.querySelectorAll(".case")[1]!);
    alarms = [alarm(4), ...alarms.slice(1)];
    await pass(30_000);
    await pass(30_000);
    // Number 3 was closed by somebody else, and number 4 waits to be shown.
    expect(document.querySelectorAll(".case")[0]).toHaveTextContent("Somebody has closed it already");
    expect(post.mock.calls.filter(([path]) => path.endsWith("/close"))).toHaveLength(1);
    expect(button("One more has come. Show it")).toBeInTheDocument();
  });

  it("leaves a Mac in its place that somebody else has let work", async () => {
    macs = [mac(2), mac(1)];
    render(<Today />);
    await pass(1_100);
    macs = [mac(2, { checked: true }), mac(1)];
    await pass(30_000);
    const [first, second] = [...document.querySelectorAll(".case")];
    expect(first).toHaveTextContent("Mac 2 may work: somebody has said yes already.");
    expect(within(second as HTMLElement).getByRole("button", { name: "Let it work : Mac 1" })).toBeInTheDocument();
  });

  it("takes no press for a moment where something has to move", async () => {
    render(<Today />);
    await pass(1_100);
    // The line is higher than the row was, as with a very large type.
    fireEvent.click(button("Invite ann@example.org"));
    height = 200;
    await pass(50);
    press(1);
    await pass(300);
    expect(invited()).toEqual(["ann"]);
    await pass(1_000);
    press(1);
    await pass(50);
    expect(invited()).toEqual(["ann", "bob"]);
  });
});
