/** /connect for a computer that is no Mac (docs/contracts/earn-computer-v1.md), and the code for one without a browser. */
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { CodeForComputer } from "@/app/connect/connect-computer";
import { ConnectMac } from "@/app/connect/connect-mac";
import { onA, readThisComputer, readThisMac } from "@/lib/this-mac";

const refresh = vi.hoisted(() => vi.fn());
vi.mock("next-auth/react", () => ({ signOut: vi.fn() }));
vi.mock("next/navigation", () => ({ useRouter: () => ({ refresh }) }));

const SECRET = "ab".repeat(32);
const MACHINE = "11111111-1111-4111-8111-111111111111";

/** What the program opens; its own test (connect.rs) holds the same words. */
const facts = (change: Record<string, string> = {}) =>
  `#${new URLSearchParams({ v: "1", s: SECRET, system: "linux", name: "laptop", memory: "16", cpus: "8", programs: "on", ...change })}`;

let status = 201;
let code = "x";
let asked: unknown;
let posts = 0;
/** The machines of the account, or null: the server does not say. */
let machines: string[] | null;
let state: object;
const leave = vi.fn();
const ALICE = { id: "id of alice", email: "a@example.org" };

const on = (platform: string, userAgent = "", fingers = 0) => vi.stubGlobal("navigator", { platform, userAgent, maxTouchPoints: fingers });
const open = async (hash: string, account: typeof ALICE | null = ALICE) => {
  cleanup();
  window.history.replaceState(null, "", `/connect${hash}`);
  render(<ConnectMac account={account} leave={leave} />);
  await act(async () => {});
};
const press = async (name: string) => {
  fireEvent.click(screen.getByRole("button", { name }));
  await act(async () => {});
};
const heading = () => screen.getByRole("heading", { level: 1 }).textContent;

beforeEach(() => {
  localStorage.clear();
  status = 201;
  code = "x";
  asked = undefined;
  posts = 0;
  machines = [];
  state = { state: "online", machine: { id: MACHINE, name: "laptop (2)" } };
  leave.mockClear();
  refresh.mockClear();
  on("Linux x86_64");
  // The browser client keeps the first one that it has seen.
  if (!vi.isMockFunction(globalThis.fetch)) {
    globalThis.fetch = vi.fn(async (path: RequestInfo | URL, init?: RequestInit) => {
      if (String(path).endsWith("/dashboard")) {
        return machines ? Response.json({ providers: machines.map((value) => ({ id: { value } })) }) : Response.json({ code: "x", message: "y" }, { status: 503 });
      }
      if (init?.method !== "POST") return Response.json(state);
      posts += 1;
      asked = JSON.parse(String(init.body));
      return status === 201
        ? Response.json({ id: "id1", token: "token1", expires_in: 1800 }, { status })
        : Response.json({ code, message: "y" }, { status });
    }) as unknown as typeof fetch;
  }
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("what stands behind the #", () => {
  it("is read as the program writes it, and is no Mac", () => {
    expect(readThisComputer(facts())).toEqual({ secret: SECRET, name: "laptop", system: "linux", programs: true, machine: null });
    expect(readThisMac(facts())).toBeNull();
    expect(readThisComputer(facts({ system: "windows", programs: "off", machine: MACHINE }))).toMatchObject({ system: "windows", programs: false, machine: MACHINE });
    expect(readThisComputer(facts({ name: " " }))?.name).toBe("Computer");
  });

  it("is nothing if it is from somewhere else", () => {
    for (const wrong of ["", "#connected", facts({ v: "2" }), facts({ s: "short" }), facts({ system: "" }), facts({ system: "macos" })]) {
      expect(readThisComputer(wrong), wrong).toBeNull();
    }
  });
});

describe("/connect at a computer with Linux", () => {
  it("connects it over the program on it, and asks for no switch", async () => {
    await open(facts());
    expect(heading()).toBe("Connect this computer?");
    expect(document.body).toHaveTextContent("“laptop”, at which you sit now, to the account a@example.org.");
    expect(document.body).toHaveTextContent("Programs of people whom you do not know run on this computer");
    expect(document.body).toHaveTextContent("It earns nothing yet: customers cannot order this today.");
    expect(document.body).not.toHaveTextContent(/Mac|Terminal/);
    expect(screen.queryByRole("switch")).toBeNull();
    expect(window.location.hash).toBe("");

    await press("Connect it");
    expect(asked).toEqual({ account_id: ALICE.id });
    expect(leave).toHaveBeenCalledTimes(1);
    // No word more: the program refuses an order that it does not know.
    expect(leave).toHaveBeenCalledWith(`http://127.0.0.1:7777/connect#s=${SECRET}&token=token1`);

    vi.useFakeTimers({ now: Date.now(), toFake: ["setTimeout", "clearTimeout", "Date"] });
    await open("#connected");
    expect(heading()).toBe("laptop is connected");
    expect(localStorage.getItem("iogrid-this-mac")).not.toContain(SECRET);
    await act(async () => vi.advanceTimersByTimeAsync(6_000));
    expect(screen.getByTestId("machine-status")).toHaveTextContent("laptop (2) has given its first sign.");
    expect(document.body).toHaveTextContent("It is in your account a@example.org.");
    expect(document.body).toHaveTextContent("Go back to ioGrid on this computer: the switch stands on there in a moment.");
    expect(screen.getByRole("link", { name: "See what it does" })).toHaveAttribute("href", `/macs/${MACHINE}`);
  });

  it("with nothing switched on says so, before and after", async () => {
    await open(facts({ programs: "off" }));
    expect(document.body).toHaveTextContent("Nothing is switched on there, so it does nothing for others.");
    expect(document.body).not.toHaveTextContent("Programs of people");
    await press("Connect it");
    await open("#connected");
    expect(document.body).toHaveTextContent("It does nothing for others yet.");
    expect(document.body).not.toHaveTextContent("the switch stands on");
  });

  it("signs in first, and has the computer when he is back", async () => {
    await open(facts(), null);
    expect(heading()).toBe("Sign in to connect laptop");
    const link = screen.getByRole("link", { name: "Sign in" });
    expect(link).toHaveAttribute("href", "/in?to=%2Fconnect");
    expect(link.outerHTML).not.toContain(SECRET);
    await open("");
    expect(heading()).toBe("Connect this computer?");
  });

  it("gives no token on another device: whatever listens there is not this program", async () => {
    for (const [platform, agent] of [
      ["Win32", ""],
      ["MacIntel", ""],
      ["Linux armv8l", "Mozilla/5.0 (Linux; Android 16; Pixel 10)"],
    ] as const) {
      on(platform, agent);
      await open(facts());
      expect(heading(), platform).toBe("Open this on the computer itself");
      expect(screen.getByRole("link", { name: "Connect it with a code" })).toHaveAttribute("href", "/connect?code");
      expect(localStorage.getItem("iogrid-this-mac")).toBeNull();
      await open("");
      expect(screen.queryByRole("button")).toBeNull();
    }
    on("Linux x86_64", "Mozilla/5.0 (X11; Linux x86_64)", 10);
    expect(onA("linux"), "a laptop with a touch screen").toBe(true);
    expect(onA("windows")).toBe(false);
  });

  it("that is in this account already has nothing to do", async () => {
    machines = [MACHINE];
    await open(facts({ machine: MACHINE }));
    expect(heading()).toBe("laptop is connected");
    expect(screen.queryByRole("button")).toBeNull();
    expect(screen.getByRole("link", { name: "See what it does" })).toHaveAttribute("href", `/macs/${MACHINE}`);
  });

  it("that was taken out of it connects again", async () => {
    await open(facts({ machine: MACHINE }));
    expect(heading()).toBe("Connect this computer?");
    expect(document.body).toHaveTextContent("It was connected before, but it is not among your computers now.");
  });

  it("is not connected twice because the server does not say whose it is", async () => {
    machines = null;
    await open(facts({ machine: MACHINE }));
    expect(heading()).toBe("ioGrid does not answer");
    machines = [MACHINE];
    await press("Try again");
    expect(heading()).toBe("laptop is connected");
    expect(posts).toBe(0);
  });

  it("connects nothing to another account than the one on the page", async () => {
    status = 409;
    code = "another_account";
    await open(facts());
    await press("Connect it");
    expect(refresh).toHaveBeenCalledTimes(1);
    expect(leave).not.toHaveBeenCalled();
    expect(screen.getByRole("alert")).toHaveTextContent("You are signed in with another account now. Nothing was connected.");
  });

  it("says what to do when the browser did not reach the program", async () => {
    await open(facts());
    await press("Connect it");
    await open("");
    expect(screen.getByRole("alert")).toHaveTextContent(/did not reach the program on this computer: Open ioGrid.*press “Connect”/);
    expect(screen.getByRole("button", { name: "Connect it" })).toBeEnabled();
  });
});

describe("/connect?code", () => {
  const show = async (account: typeof ALICE | null = ALICE) => {
    cleanup();
    render(<CodeForComputer account={account} />);
    await act(async () => {});
  };

  it("signs in first, and comes back to the same page", async () => {
    await show(null);
    expect(screen.getByRole("link", { name: "Sign in" })).toHaveAttribute("href", "/in?to=%2Fconnect%3Fcode");
    expect(posts).toBe(0);
  });

  it("gives a code when somebody asks for it, and shows the computer that has used it", async () => {
    vi.useFakeTimers({ now: Date.now(), toFake: ["setTimeout", "clearTimeout", "Date"] });
    state = { state: "waiting" };
    await show();
    expect(document.body).toHaveTextContent("It goes to the account a@example.org.");
    expect(posts, "loading the page again makes none").toBe(0);
    await press("Show the code");
    expect(asked).toEqual({ account_id: ALICE.id });
    expect(screen.getByRole("region", { name: "The code" })).toHaveTextContent("token1");
    expect(document.body).toHaveTextContent(/works once, for 30 minutes.*Do not pass it on/);
    expect(screen.getByTestId("machine-status")).toHaveTextContent("We wait for the computer.");

    state = { state: "paired", machine: { id: MACHINE, name: "server" } };
    await act(async () => vi.advanceTimersByTimeAsync(6_000));
    expect(screen.getByTestId("machine-status")).toHaveTextContent("server is in your account now. Go on at the computer.");
    expect(document.body, "it is used up").not.toHaveTextContent("token1");
    expect(screen.getByRole("link", { name: "See what it does" })).toHaveAttribute("href", `/macs/${MACHINE}`);
  });

  it("takes the code away when its time is over, and gives a new one", async () => {
    vi.useFakeTimers({ now: Date.now(), toFake: ["setTimeout", "clearTimeout", "Date"] });
    state = { state: "waiting" };
    await show();
    await press("Show the code");
    await act(async () => vi.advanceTimersByTimeAsync(30 * 60_000 + 1_000));
    expect(document.body).not.toHaveTextContent("token1");
    expect(screen.getByTestId("machine-status")).toHaveTextContent("If you have typed it already, the computer still appears here.");
    await press("Show a new code");
    expect(posts).toBe(2);
    expect(document.body).toHaveTextContent("token1");
  });

  it("says why there is none", async () => {
    status = 429;
    await show();
    await press("Show the code");
    expect(screen.getByRole("alert")).toHaveTextContent("You have tried too often.");
    status = 409;
    code = "another_account";
    await press("Show the code");
    expect(refresh).toHaveBeenCalledTimes(1);
    expect(screen.getByRole("alert")).toHaveTextContent("You are signed in with another account now.");
  });
});
