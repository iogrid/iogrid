/** Which version each machine has, and how an administrator gives one out (docs/RUNBOOKS.md 11). */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";

import { Versions } from "@/app/versions/versions";
import type { Order, Program as Machine, Programs as View } from "@/components/macs/macs";
import { howFar } from "@/components/macs/orders";

const toasted = vi.hoisted(() => ({ success: vi.fn(), error: vi.fn() }));
vi.mock("sonner", () => ({ toast: toasted }));

const mac = (n: number, more: Partial<Machine> = {}): Machine => ({
  provider_id: `${n}1111111-0000-4000-8000-000000000001`,
  name: `Mac ${n}`,
  platform: "macos",
  version: "0.1.7",
  state: "current",
  customers: 0,
  seen_at: "2026-12-26T10:00:00Z",
  silent: false,
  always: false,
  pressed: false,
  refused: false,
  ...more,
});
const order: Order = {
  at: "2026-12-26T09:00:00Z", by: "somebody", reason: "all", version: "0.1.8", way: "offer", share: 100,
  machines: null, every_system: false, what: "Phones start faster.",
};
const view: View = {
  machines: [
    mac(1),
    mac(2, { state: "failed", why: "it does not start", wanted: { version: "0.1.8", way: "self" } }),
    mac(3, { version: "0.1.6", state: "old" }),
  ],
  orders: [order],
  log: [{ ...order, insist: true }, { ...order, at: "2026-12-26T08:00:00Z", share: 10 }],
  versions: { "0.1.6": 1, "0.1.7": 2 },
};
const sent: unknown[] = [];
let answer: () => Response;

beforeEach(() => {
  sent.length = 0;
  toasted.success.mockClear();
  toasted.error.mockClear();
  answer = () => Response.json({ machines: 2 });
  vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
    if (init?.method !== "POST") return Response.json(view);
    expect(String(url)).toMatch(/\/api\/v1\/admin\/programs\/orders$/);
    sent.push(JSON.parse(String(init.body)));
    return answer();
  }));
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const write = (label: string | RegExp, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } });
const give = () => screen.getByRole("button", { name: "Give the order" });

describe("the versions of the machines", () => {
  it("shows how many have which, how far each is, and why it does not get on", async () => {
    render(<Versions />);
    expect(await screen.findByRole("heading", { name: "0.1.7: 2 machines, 0.1.6: 1 machine" })).toBeVisible();
    const [first, second, third] = screen.getAllByTestId("machine");
    expect(first).toHaveTextContent("Mac 1 macos");
    expect(first).toHaveTextContent("Has 0.1.7. Up to date.");
    expect(second).toHaveTextContent(/Has 0\.1\.7, should have 0\.1\.8\. Failed\..*it does not start\./);
    expect(third).toHaveTextContent("Needs the command once");
    expect(screen.getByText(/Somebody insisted/)).toBeInTheDocument();
    expect(screen.getByTestId("order")).toHaveTextContent(/0\.1\.8 for 100 % of the Macs\. ?The owner is told, and decides.*Phones start faster\..*somebody: all/);
  });

  it.each<[Partial<Machine>, string]>([
    [{ state: "waiting", customers: 2, pressed: true }, "waits for 2, owner said yes"],
    [{ wanted: { version: "0.1.8" } }, "has not heard it yet"],
    [{ state: "failed", refused: true, always: true }, "failed, always by itself, gets no orders"],
  ])("has words for %o", (more, words) => expect(howFar(mac(1, more))).toBe(words));

  it("gives a version to a share and to machines by name", async () => {
    render(<Versions />);
    fireEvent.click(await screen.findByRole("checkbox", { name: "Name Mac 2 in the order" }));
    write("Version", "0.1.8");
    write("What is new, for the owner", "Phones start faster.");
    write(/^Of 100 Macs/, "10");
    write("Why, for our record", "first ones");
    fireEvent.click(give());
    await waitFor(() => expect(toasted.success).toHaveBeenCalledWith("0.1.8 is meant for 2 machines that have an older one."));
    expect(sent).toEqual([
      { version: "0.1.8", what: "Phones start faster.", way: "offer", reason: "first ones", share: 10, machines: [mac(2).provider_id] },
    ]);
  });

  it("says from when on a machine must have it, and ends what runs only with a second word", async () => {
    render(<Versions />);
    await screen.findAllByTestId("machine");
    expect(give()).toBeDisabled(); // it is for nobody
    write("How", "must");
    write("Version", "0.1.8");
    write("What is new, for the owner", "A fault is repaired.");
    write("From then on it gets no orders without it", "2026-12-28T09:00");
    write(/^Of 100 Macs/, "100");
    write("Why, for our record", "danger");
    fireEvent.click(give());
    await waitFor(() => expect(sent).toHaveLength(1));
    expect(sent[0]).toMatchObject({ way: "must", now: false, due: new Date("2026-12-28T09:00").toISOString() });
    await waitFor(() => expect(give()).toBeEnabled());
    fireEvent.click(screen.getByRole("checkbox", { name: /For a real danger/ }));
    fireEvent.click(give());
    await waitFor(() => expect(sent).toHaveLength(2));
    expect(sent[1]).toMatchObject({ now: true });
  });

  it("says what is against an order, and takes it only from somebody who insists", async () => {
    render(<Versions />);
    fireEvent.click(await screen.findByRole("checkbox", { name: "Name Mac 2 in the order" }));
    write("Version", "0.1.8");
    write("What is new, for the owner", "Phones start faster.");
    write(/^Of 100 Macs/, "100");
    write("Why, for our record", "all");
    answer = () => Response.json({ code: "insist", message: "no Mac has run 0.1.8" }, { status: 409 });
    fireEvent.click(give());
    expect(await screen.findByRole("alert")).toHaveTextContent("Not ordered yet: no Mac has run 0.1.8.");
    expect(toasted.error).not.toHaveBeenCalled();
    // Another order needs its own word.
    write(/^Of 100 Macs/, "50");
    expect(screen.queryByRole("alert")).toBeNull();
    fireEvent.click(give());
    await screen.findByRole("alert");
    fireEvent.click(screen.getByRole("checkbox", { name: "Name Mac 1 in the order" }));
    expect(screen.queryByRole("alert")).toBeNull();
    fireEvent.click(give());
    await screen.findByRole("alert");
    answer = () => Response.json({ machines: 2 });
    fireEvent.click(screen.getByRole("button", { name: "Do it all the same" }));
    await waitFor(() => expect(toasted.success).toHaveBeenCalled());
    expect(screen.queryByRole("alert")).toBeNull();
    expect(sent.map((body) => (body as { insist?: boolean }).insist)).toEqual([undefined, undefined, undefined, true]);
    expect(sent[3]).toMatchObject({ share: 50, machines: [mac(2).provider_id, mac(1).provider_id] });
  });

  it("stops an order with a reason, and says when nothing has changed", async () => {
    render(<Versions />);
    const box = within(await screen.findByTestId("order"));
    fireEvent.change(box.getByRole("textbox"), { target: { value: "it loses the network" } });
    fireEvent.click(box.getByRole("button", { name: "Stop it" }));
    await waitFor(() => expect(toasted.success).toHaveBeenCalled());
    expect(sent).toEqual([{ version: "0.1.8", way: "offer", share: 0, reason: "it loses the network" }]);
    answer = () => Response.json({ error: "not_released", message: "there is no signed package" }, { status: 409 });
    fireEvent.click(box.getByRole("button", { name: "Stop it" }));
    await waitFor(() => expect(toasted.error).toHaveBeenCalledWith(expect.stringContaining("Nothing has changed: ")));
  });
});
