/**
 * Own programs on other people's computers (docs/contracts/programs-v1.md): what they cost, how one is ordered, and what
 * the page says while it runs. The orders are those of the contract's vectors.
 */
import fs from "node:fs";
import path from "node:path";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { NewProgram } from "@/components/programs/new-program";
import { OneProgram } from "@/components/programs/one-program";
import { Programs } from "@/components/programs/programs";
import { SOON } from "@/content/products";
import { Said } from "@/design";
import * as api from "@/lib/api";
import { ApiError, type ApiClient } from "@/lib/api";
import { grid, minuteOf, nameOf, why, type Program, type ProgramOrder } from "@/lib/programs";
import { settles } from "./settles";

const W = "22222222-2222-4222-8222-222222222222";
vi.mock("@/lib/use-workspace", () => ({
  useWorkspace: () => ({ id: W, error: null, all: [{ id: W, name: "sam", own: true }] }),
  useWorkspaceLink: () => (href: string) => href,
}));
const push = vi.hoisted(() => vi.fn());
vi.mock("next/navigation", () => ({ useSearchParams: () => new URLSearchParams(), usePathname: () => "/programs", useRouter: () => ({ push }) }));
vi.mock("@/lib/wallet", async (all) => ({ ...(await all<object>()), useWallet: () => ({}), sumOf: () => ({ all: 170_000_000_000n }) }));

const ID = "0123456789abcdef0123456789abcdef";
const AT = "/api/v1/customer/programs";
const program = (more: Partial<Program> = {}): Program => ({
  id: ID,
  name: "speech",
  order: { image: "ghcr.io/example/speech:1", cpus: 4, memory_mib: 8192, card_memory_mib: 8192, stays: true, port: 8080, copies: 1 },
  state: "ready",
  copies: [{ copy: 1, state: "ready", ready_at: new Date().toISOString() }],
  url: "https://p-abc.example.org",
  grid_per_minute: "0.03",
  grid_charged: "1.2",
  created_at: new Date().toISOString(),
  ...more,
});

let mine: Program[] | ApiError;
const get = vi.fn(async (path: string) => {
  if (mine instanceof ApiError) throw mine;
  const at = path.split("?")[0]!;
  if (at === AT) return { programs: mine };
  const one = mine.find((p) => at === `${AT}/${p.id}`);
  if (one) return one;
  throw new ApiError(404, "not_found", "");
});
const post = vi.fn(async (_path: string, body: ProgramOrder, _more: { headers: Record<string, string> }) => program({ order: body }));
const del = vi.fn(async (_path: string) => program({ state: "stopping" }));
const off = new ApiError(503, "programs_off", "off");

const show = async (page: React.ReactElement) => {
  await act(async () => void render(<Said>{page}</Said>));
};
const field = (name: string | RegExp) => screen.getByLabelText(name);
const fill = (name: string | RegExp, value: string) => fireEvent.change(field(name), { target: { value } });
const press = async (name: string | RegExp) => {
  const button = screen.getByRole("button", { name });
  await settles(button);
  await act(async () => void fireEvent.click(button));
};
const main = () => screen.getByRole("main");

beforeEach(() => {
  mine = [];
  vi.spyOn(api, "browserApi").mockReturnValue({ get, post, del } as unknown as ApiClient);
  vi.stubGlobal("fetch", vi.fn(async () => new Response("", { status: 404 })));
});
afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  for (const f of [get, post, del, push]) f.mockClear();
});

describe("what a minute costs", () => {
  const { orders } = JSON.parse(fs.readFileSync(path.resolve(__dirname, "../../../docs/contracts/programs-v1/vectors.json"), "utf8")) as {
    orders: { order: ProgramOrder; size: number }[];
  };

  it("counts the size as the contract does", () => {
    for (const { order, size } of orders) {
      const rate = order.stays ? 2 : 20;
      expect(minuteOf({ ...order, card_memory_mib: 0, copies: 1 }), order.image).toBe(size * rate);
    }
  });

  it.each<[string, Parameters<typeof minuteOf>[0], string]>([
    ["one that stays", { stays: true }, "0.002"],
    ["one that ends", {}, "0.02"],
    ["memory gives more than the processors", { cpus: 1, memory_mib: 5_000 }, "0.06"],
    ["a card, with what is in its price", { cpus: 4, memory_mib: 8_192, card_memory_mib: 8_192, stays: true }, "0.03"],
    ["a card of more than 16 GB", { cpus: 4, memory_mib: 8_192, card_memory_mib: 24_576 }, "0.06"],
    ["a card, and more than is in its price", { cpus: 6, memory_mib: 8_192, card_memory_mib: 8_192, stays: true }, "0.07"],
    ["each copy by itself", { cpus: 2, memory_mib: 4_096, stays: true, copies: 3 }, "0.012"],
  ])("%s", (_, order, price) => expect(grid(minuteOf(order))).toBe(price));

  it("the name of a program without one is that of its image", () => {
    expect(nameOf({ order: { image: "localhost:5000/team/app:1.2@sha256:aa" } })).toBe("app");
    expect(nameOf({ order: { image: "busybox" } })).toBe("busybox");
  });

  it("a refusal says what the service says about the order, and nothing of what is inside", () => {
    expect(why(new ApiError(400, "bad_order", "stays or ends_after_secs"))).toBe("Stays or ends_after_secs.");
    expect(why(new ApiError(500, "internal", "pq: no such table"))).toBe("That did not work. Try it once more.");
    expect(why(new ApiError(402, "insufficient_credit", "x"))).toBe("You do not have enough GRID for it. Buy some, then start it.");
  });
});

describe("while programs are not switched on", () => {
  beforeEach(() => void (mine = off));

  it("the list says so in one sentence, and shows how it will be", async () => {
    await show(<Programs />);
    expect(main()).toHaveTextContent("ioGrid does not take programs yet.");
    expect(screen.getByRole("link", { name: /^Tell me when/ })).toHaveAttribute("href", "/soon/box");
    expect(screen.getByRole("link", { name: "See how it will be" })).toHaveAttribute("href", "/programs/new");
    expect(screen.queryByRole("link", { name: "Start a program" })).toBeNull();
  });

  it("the form can be read, names no price as /soon/box names none, and orders nothing", async () => {
    await show(<NewProgram />);
    expect(main()).toHaveTextContent("ioGrid does not take programs yet. You see here how it will be, and nothing can be started or paid.");
    expect(main()).toHaveTextContent("What it costs will stand here before you start it.");
    fireEvent.click(screen.getByRole("radio", { name: /^It goes on when one goes off/ }));
    expect(main()).not.toHaveTextContent(/GRID a (?:minute|day)|\d a day/);
    expect(SOON.box.more).toContainEqual(["No price and no date yet", "We say both before they open."]);
    fill("Its image", "ghcr.io/example/app:1");
    const button = screen.getByRole("button", { name: "Not open yet" });
    expect(button).toBeDisabled();
    fireEvent.submit(button.closest("form")!);
    expect(post).not.toHaveBeenCalled();
  });
});

describe("the order", () => {
  const sent = () => post.mock.calls.at(-1)![1];

  it("has the four choices of how safe it is, each with what it costs", async () => {
    await show(<NewProgram />);
    const safe = screen.getByRole("group", { name: "How safe?" });
    expect(within(safe).getByRole("radio", { name: /^One computer/ })).toBeChecked();
    expect(main()).toHaveTextContent("Day and night, until you stop it. When it ends, it begins again.");
    // What is not protected is said before the order.
    expect(main()).toHaveTextContent("somebody with full rights on that computer could look into it while it runs");
    expect(main()).toHaveTextContent("Requests and answers pass through our servers and are not kept. What your program writes is kept there, encrypted, until 7 days after its end.");
    expect(safe).toHaveTextContent("When it goes off, your program starts anew on another one. 0.002 GRID a minute.");
    expect(safe).toHaveTextContent("2 copies run at the same time, each in another home. 0.004 GRID a minute.");
    const also = screen.getByRole("group", { name: "And also" });
    expect(within(also).getByRole("checkbox", { name: /^Only in one country/ })).toBeEnabled();
    expect(also).toHaveTextContent("It costs the same, and it may wait longer.");
    // No such thing exists: it can be seen, and nobody can order it.
    const data = within(also).getByRole("checkbox", { name: /^A copy of its data/ });
    expect(data).toBeDisabled();
    expect(also).toHaveTextContent("Not possible yet. What it keeps is gone with its computer, so write it to a place of yours.");
  });

  it("sends what was chosen, once, and opens its page", async () => {
    await show(<NewProgram />);
    fill("Its image", " ghcr.io/example/speech:1 ");
    fireEvent.click(screen.getByRole("button", { name: "8 GB" }));
    fireEvent.click(screen.getByRole("radio", { name: /^It goes on when one goes off/ }));
    fireEvent.click(screen.getByRole("checkbox", { name: /^Only in one country/ }));
    fill("Which country?", "de");
    const looked = screen.getByRole("checkbox", { name: /^Only a computer that ioGrid has looked at/ });
    expect(looked).not.toBeChecked();
    fireEvent.click(looked);
    expect(main()).toHaveTextContent("Germany");
    expect(main()).toHaveTextContent("0.06 GRID a minute, 86.4 a day");
    await press("Start it");
    expect(sent()).toEqual({
      image: "ghcr.io/example/speech:1", cpus: 4, memory_mib: 8192, card_memory_mib: 8192, stays: true, port: 8080, copies: 2, country: "DE", checked: true,
    });
    expect(post.mock.calls[0]![0]).toBe(`${AT}?workspace_id=${W}`);
    expect(push).toHaveBeenCalledWith(`/programs/${ID}`);
  });

  it("one that ends has no copies and no port, and says what it costs at most", async () => {
    await show(<NewProgram />);
    fill("Its image", "busybox");
    fireEvent.click(screen.getByRole("button", { name: "It ends" }));
    expect(screen.getByRole("radio", { name: /^It goes on when one goes off/ })).toBeDisabled();
    expect(main()).toHaveTextContent("0.02 GRID a minute, at most 1.2 in all");
    // Nobody but its computer sees that it runs, and that stands where it is ordered.
    expect(main()).toHaveTextContent("Without a port only its computer sees that your program runs, and you pay on its word.");
    expect(main()).toHaveTextContent("You pay from the moment it is ready.");
    fill(/^What it gets at the start/, "echo\nhello world\n");
    await press("Start it");
    expect(sent()).toEqual({ image: "busybox", cpus: 1, memory_mib: 2048, ends_after_secs: 3600, arguments: ["echo", "hello world"] });
  });

  it("the same order sent again after a fault is the same order, a changed one is not", async () => {
    post.mockRejectedValueOnce(new ApiError(502, "bad_gateway", ""));
    await show(<NewProgram />);
    fill("Its image", "busybox");
    await press("Start it");
    expect(screen.getByRole("alert")).toHaveTextContent("That did not work. Try it once more.");
    await press("Start it");
    const key = (n: number) => post.mock.calls[n]![2].headers["Idempotency-Key"];
    expect(key(0)).toMatch(/^[0-9a-f-]{36}$/);
    expect(key(1)).toBe(key(0));
  });

  it("without an image, or with two letters that are no country, nothing is sent", async () => {
    await show(<NewProgram />);
    fireEvent.click(screen.getByRole("checkbox", { name: /^Only in one country/ }));
    await press("Start it");
    expect(main()).toHaveTextContent("Which image shall run?");
    expect(main()).toHaveTextContent("Two letters of a country, for example DE.");
    expect(post).not.toHaveBeenCalled();
  });

  it("a setting is typed hidden, and goes only into the order", async () => {
    await show(<NewProgram />);
    fill("Its image", "busybox");
    fireEvent.click(screen.getByRole("button", { name: "Add a setting" }));
    fill("Setting 1", "MODEL");
    expect(field("Its value")).toHaveAttribute("type", "password");
    fill("Its value", "small");
    await press("Start it");
    expect(sent().settings).toEqual({ MODEL: "small" });
    expect(post.mock.calls[0]![0]).not.toContain("small");
  });
});

describe("one program", () => {
  it("says what it does, where it answers and what it costs", async () => {
    mine = [program()];
    await show(<OneProgram id={ID} />);
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("speech runs.");
    expect(main()).toHaveTextContent("1.2 GRID so far");
    expect(main()).toHaveTextContent("0.03 GRID for each minute that it runs.");
    expect(main()).toHaveTextContent("it stays until you stop it. When it ends, it begins again");
    expect(main()).toHaveTextContent("https://p-abc.example.org");
    expect(main()).toHaveTextContent('curl -H "Authorization: Bearer $IOGRID_API_KEY" https://p-abc.example.org');
    expect(main()).toHaveTextContent("4 processors, 8 GB of memory, a graphics card with 8 GB");
  });

  it("on its way shows the steps, and that it costs nothing before it runs", async () => {
    mine = [program({ state: "fetching", url: undefined, grid_charged: "0", copies: [{ copy: 1, state: "fetching" }] })];
    await show(<OneProgram id={ID} />);
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("speech is on its way to a computer.");
    expect(screen.getByRole("progressbar", { name: "The computer fetches the image" })).toBeInTheDocument();
    expect(main()).toHaveTextContent("It costs nothing before it runs.");
    expect(main()).not.toHaveTextContent("Its address");
  });

  it("stops after one question", async () => {
    mine = [program()];
    await show(<OneProgram id={ID} />);
    await press("Stop it");
    expect(del).not.toHaveBeenCalled();
    const asks = screen.getByRole("dialog", { name: "Stop speech?" });
    const yes = within(asks).getByRole("button", { name: "Stop it" });
    await settles(yes);
    await act(async () => void fireEvent.click(yes));
    expect(del).toHaveBeenCalledWith(`${AT}/${ID}?workspace_id=${W}`);
  });

  it("a member of a team reads that they may neither stop nor start one", async () => {
    const no = new ApiError(403, "owner_or_admin_only", "only an owner or admin of the workspace may do that");
    mine = [program()];
    del.mockRejectedValueOnce(no);
    await show(<OneProgram id={ID} />);
    await press("Stop it");
    const asks = screen.getByRole("dialog", { name: "Stop speech?" });
    const yes = within(asks).getByRole("button", { name: "Stop it" });
    await settles(yes);
    await act(async () => void fireEvent.click(yes));
    expect(within(asks).getByRole("alert")).toHaveTextContent("Only an owner or an admin of the team can do this. Ask one of them.");
    expect(why(no)).toBe("Only an owner or an admin of the team can do this. Ask one of them.");
  });

  it("is over: why, what it cost, and no button any more", async () => {
    mine = [program({ state: "stopped", reason: "Your GRID are used up.", ended_at: new Date().toISOString() })];
    await show(<OneProgram id={ID} />);
    expect(main()).toHaveTextContent("Your GRID are used up.");
    expect(main()).toHaveTextContent("Nothing more is taken.");
    expect(screen.queryByRole("button", { name: "Stop it" })).toBeNull();
    expect(main()).not.toHaveTextContent("Its address");
  });

  it("shows what it writes, and begins anew when it runs on another computer", async () => {
    vi.useFakeTimers();
    try {
      mine = [program()];
      let run = "1";
      const text: Record<string, string> = { "1": "first line\n", "2": "anew\n" };
      const asked: string[] = [];
      vi.stubGlobal("fetch", vi.fn(async (at: string) => {
        asked.push(at);
        const from = Number(new URL(at, "http://x").searchParams.get("from"));
        return new Response(text[run]!.slice(from), { headers: { "iogrid-next": String(text[run]!.length), "iogrid-run": run } });
      }));
      await show(<OneProgram id={ID} />);
      const log = () => screen.getByLabelText("What speech writes").textContent;
      expect(asked[0]).toBe(`${AT}/${ID}/logs?workspace_id=${W}&copy=1&from=0`);
      expect(log()).toBe("first line\n");
      text["1"] += "second\n";
      await act(async () => void (await vi.advanceTimersByTimeAsync(4_100)));
      expect(log()).toBe("first line\nsecond\n");
      run = "2";
      await act(async () => void (await vi.advanceTimersByTimeAsync(4_100)));
      expect(log()).toBe("anew\n");
    } finally {
      vi.useRealTimers();
    }
  });
});

describe("the list", () => {
  it("has what runs with its price, and what is over with its sum", async () => {
    mine = [program(), program({ id: "f".repeat(32), name: "", state: "ended", grid_charged: "0.4", order: { image: "busybox", ends_after_secs: 600 } })];
    await show(<Programs />);
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Your program runs.");
    expect(screen.getByRole("list", { name: "They run now" })).toHaveTextContent(/speechIt runs\. 4 processors, .*, 0\.03 GRID a minute\./);
    expect(screen.getByRole("list", { name: "They are over" })).toHaveTextContent(/busyboxIt has ended\. 0\.4 GRID in all\./);
  });

  it("a fault is said, and what was there stays", async () => {
    mine = new ApiError(502, "bad_gateway", "");
    await show(<Programs />);
    expect(main()).toHaveTextContent("That did not work. Try it once more.");
    expect(screen.getByRole("button", { name: "Try again" })).toBeVisible();
  });
});
