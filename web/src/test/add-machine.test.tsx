/** #859 — /onboard: one command, then the machine as soon as it is online. */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";

import { AddMachine } from "@/app/onboard/add-machine";
import { GRACE_MS } from "@/lib/use-machine-watch";

const TOKENS = "/api/v1/provide/pairing-tokens";
const START = Date.parse("2026-12-23T10:00:00Z");
const HALF_HOUR = 1_800_000;

type State = "waiting" | "expired" | "paired" | "online";

/** What the server knows about each command, by its id. */
let states: Record<string, { state: State; name?: string }>;
let status: Record<string, number>;
let calls: string[];
/** The server takes the request and never answers. */
let silent: boolean;

const issued = () => Object.keys(states).length;
const polls = () => calls.filter((c) => c.startsWith("GET ")).length;

async function pass(ms: number) {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
}

async function click(name: RegExp) {
  fireEvent.click(screen.getByRole("button", { name }));
  await pass(0);
}

function setHidden(hidden: boolean) {
  Object.defineProperty(document, "hidden", {
    configurable: true,
    get: () => hidden,
  });
  document.dispatchEvent(new Event("visibilitychange"));
}

beforeEach(() => {
  vi.useFakeTimers();
  vi.setSystemTime(START);
  states = {};
  status = {};
  calls = [];
  silent = false;
  // The memoised browser client binds fetch once, so the stub stays the same
  // function and reads the state above.
  if (!vi.isMockFunction(globalThis.fetch)) {
    globalThis.fetch = vi.fn(async (url: RequestInfo | URL, init?: RequestInit) => {
      const path = String(url);
      calls.push(`${init?.method} ${path}`);
      const failure = status[init?.method ?? ""];
      if (failure) {
        return Response.json({ code: "x", message: "y" }, { status: failure });
      }
      if (path === TOKENS) {
        const id = `id${issued() + 1}`;
        states[id] = { state: "waiting" };
        return Response.json(
          {
            id,
            token: `token${issued()}`,
            // The server's clock runs ten minutes ahead of this browser.
            expires_at: new Date(Date.now() + 600_000 + HALF_HOUR).toISOString(),
            expires_in: HALF_HOUR / 1000,
          },
          { status: 201 },
        );
      }
      if (silent) {
        return new Promise<Response>((_, reject) =>
          init?.signal?.addEventListener("abort", () =>
            reject(new DOMException("aborted", "AbortError")),
          ),
        );
      }
      const { state, name } = states[path.slice(TOKENS.length + 1)];
      return Response.json(
        name ? { state, machine: { id: `m-${name}`, name } } : { state },
      );
    }) as unknown as typeof fetch;
  }
});

afterEach(() => {
  setHidden(false);
  vi.useRealTimers();
});

const IOGRID = { site: "https://iogrid.org", api: "https://api.iogrid.org" };

describe("AddMachine", () => {
  it("asks for a token only on request and shows one command per system", async () => {
    render(<AddMachine initialSystem="linux" installation={IOGRID} />);
    await pass(60_000);
    expect(calls).toEqual([]);
    expect(screen.getByRole("radio", { name: "Linux" })).toBeChecked();

    await click(/get the command/i);
    expect(calls).toEqual([`POST ${TOKENS}`]);
    expect(screen.getByTestId("install-command")).toHaveTextContent(
      "curl -fsSL https://iogrid.org/install/linux | IOGRID_PAIR_CODE=token1 sh",
    );
    expect(
      screen.getByRole("heading", { name: /run this command/i }),
    ).toHaveFocus();

    // Another system uses the same token.
    fireEvent.click(screen.getByRole("radio", { name: "Windows" }));
    expect(screen.getByTestId("install-command")).toHaveTextContent(
      "$env:IOGRID_PAIR_CODE='token1'; iwr -useb https://iogrid.org/install/win | iex",
    );
    expect(issued()).toBe(1);
  });

  it("copies the command", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.assign(navigator, { clipboard: { writeText } });
    render(<AddMachine initialSystem="mac" installation={IOGRID} />);
    await click(/get the command/i);
    await click(/copy the command/i);
    expect(writeText).toHaveBeenCalledWith(
      "curl -fsSL https://iogrid.org/install/mac | IOGRID_PAIR_CODE=token1 sh",
    );
    expect(screen.getByRole("button", { name: "Copied" })).toBeInTheDocument();
  });

  it("shows the machine when it is online and then stops asking", async () => {
    render(<AddMachine initialSystem="mac" installation={IOGRID} />);
    await click(/get the command/i);
    const box = screen.getByTestId("machine-status");
    expect(box).toHaveTextContent(/waiting for your machine/i);

    // Paired: the machine may have been in the account and online before, which
    // the server tells apart. The used command goes away, the wait goes on.
    states.id1 = { state: "paired", name: "Studio Mac" };
    await pass(5_000);
    expect(box).toHaveTextContent(
      "Studio Mac is connected to your account. Waiting for the program to report in.",
    );
    expect(box).not.toHaveTextContent(/online/);
    expect(screen.queryByTestId("install-command")).toBeNull();

    states.id1.state = "online";
    await pass(5_000);
    expect(box).toHaveTextContent("Studio Mac is online.");
    expect(screen.getByRole("link", { name: /see your machines/i })).toHaveAttribute(
      "href",
      "/provider",
    );

    const before = polls();
    await pass(60_000);
    expect(polls()).toBe(before);
    // The token is for the command only.
    expect(calls.join()).not.toContain("token1");
  });

  it("says what the machine does from now on and how to stop it", async () => {
    render(<AddMachine initialSystem="win" installation={IOGRID} switches />);
    await click(/get the command/i);
    states.id1 = { state: "online", name: "Desk" };
    await pass(5_000);
    expect(screen.getByText("What happens now").parentElement).toHaveTextContent(
      /Your internet connection carries nobody.s traffic unless you switch that on, and that is not open yet\. That is so from version 0\.1\.7/,
    );
    expect(screen.getByText("sc.exe stop iogridd")).toBeInTheDocument();
    expect(
      screen.getByText('& "$env:ProgramFiles\\iogrid\\iogridd.exe" uninstall'),
    ).toBeInTheDocument();
    expect(document.body).not.toHaveTextContent(/50 GB|5 minutes|config\.toml/);
    // What a Mac does is nothing for him.
    expect(document.body).toHaveTextContent(/Nothing yet\. Today only a Mac earns/);
    expect(document.body).not.toHaveTextContent(/prepares itself|virtual machine/);
  });

  // Until the installers fetch a program with the switches.
  it("promises no switch that the program does not have", async () => {
    render(<AddMachine initialSystem="mac" installation={IOGRID} />);
    const on = "The machine passes on customers' internet traffic as long as the program runs";
    const box = screen.getByRole("region", { name: "Before you begin" });
    expect(box).toHaveTextContent("90 GB of free space; 125 GB if Xcode is not on it. A smaller Mac earns nothing today.");
    expect(box).toHaveTextContent(on);
    fireEvent.click(screen.getByRole("radio", { name: "Linux" }));
    expect(screen.getByRole("region", { name: "Before you begin" })).toHaveTextContent(on);
    await click(/get the command/i);
    states.id1 = { state: "online", name: "Desk" };
    await pass(5_000);
    expect(screen.getByText("What happens now").parentElement).toHaveTextContent(on);
    expect(document.body).not.toHaveTextContent(/switch|0\.1\.7|Android|not open yet/);
  });

  // installer/install.sh asks for the yes, see ask_about_ios there.
  it("says on a Mac what its owner agrees to, before there is a command", async () => {
    render(<AddMachine initialSystem="mac" installation={IOGRID} switches />);
    const box = screen.getByRole("region", { name: "Before you begin" });
    for (const words of [
      /Apps of people whom you do not know/,
      /closed virtual machine/,
      /You are asked first, and a no leaves all of it off/,
      /macOS 15 or newer and 16 GB of memory\. Free space: 48 GB for Android, 90 GB for the iPhone, or 125 GB if Xcode is not on it/,
      /A build brings you 0\.425 GRID a minute\. A phone brings you 0\.425 GRID a minute for the first 20 minutes of its day, then 0\.0085 GRID a minute; when others open it by a link, always 0\.425 GRID a minute\. That is 85% of what its customer pays/,
      /A phone counts from the moment its customer sees it: its start, a minute or two, earns nothing/,
      /test network and has no value today/,
      /prepares itself for an hour or more/,
      /Private apps and phones come only after ioGrid has checked your Mac/,
      /A Mac that sleeps gets no orders.*FileVault/,
      /It keeps 50 GB of the disk for good for the iPhone, up to 85 GB if Xcode is not on the Mac, and 8 GB for Android/,
      /Apple's Rosetta is installed too, under Apple's licence/,
      /Apart from the builds and phones that you allow, your internet connection carries nobody's traffic unless you switch that on, and that is not open yet/,
    ]) {
      expect(box).toHaveTextContent(words);
    }
    expect(screen.getByRole("link", { name: "terms for owners" })).toHaveAttribute(
      "href",
      "/terms#owners",
    );
    expect(calls).toEqual([]);
    // One thing to do.
    expect(screen.getAllByRole("button")).toHaveLength(1);

    // With the command they fold up, and stay there to be read again.
    await click(/get the command/i);
    expect(screen.queryByRole("region", { name: "Before you begin" })).toBeNull();
    expect(screen.getByText("What you agreed to").closest("details")).not.toHaveAttribute("open");

    states.id1 = { state: "online", name: "Desk" };
    await pass(5_000);
    expect(document.body).toHaveTextContent(/the Mac now prepares itself/);
  });

  it("offers a file for the Mac first, once there is one", async () => {
    const file = "https://releases.example/latest/iogrid.pkg";
    render(<AddMachine initialSystem="mac" installation={IOGRID} macDownload={file} switches />);
    expect(screen.getByRole("link", { name: "Download for Mac" })).toHaveAttribute("href", file);
    expect(document.body).toHaveTextContent(/your browser opens ioGrid.*press “Connect”.*on another day too/);
    expect(document.body).toHaveTextContent("With the download or the command you accept");
    // What a Mac needs stands above it.
    const needs = screen.getByText(/A Mac that has less is connected all the same\. It is ready for sharing its network/);
    const link = screen.getByRole("link", { name: "Download for Mac" });
    expect(needs.compareDocumentPosition(link)).toBe(Node.DOCUMENT_POSITION_FOLLOWING);

    // The command stays, for whoever wants it, and is the only way elsewhere.
    fireEvent.click(screen.getByRole("radio", { name: "Linux" }));
    expect(screen.queryByRole("link", { name: "Download for Mac" })).toBeNull();
    fireEvent.click(screen.getByRole("radio", { name: "macOS" }));
    await click(/get the command/i);
    expect(screen.getByTestId("install-command")).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Download for Mac" })).toBeNull();
  });

  it("says whose the code in the command is", async () => {
    render(<AddMachine initialSystem="mac" installation={IOGRID} />);
    expect(screen.queryByRole("link", { name: "Download for Mac" })).toBeNull();
    await click(/get the command/i);
    expect(document.body).toHaveTextContent(
      /The code in this command is your own: it works once, for 30 minutes \(until .*\)\. Do not pass it on\./,
    );
  });

  it("follows its own command when two are open", async () => {
    render(<AddMachine initialSystem="mac" installation={IOGRID} />);
    render(<AddMachine initialSystem="linux" installation={IOGRID} />);
    for (const n of [0, 1]) {
      fireEvent.click(
        screen.getAllByRole("button", { name: /get the command|get a new/i })[n],
      );
      await pass(0);
    }
    states.id2 = { state: "online", name: "Attic" };
    await pass(5_000);
    const [first, second] = screen.getAllByTestId("machine-status");
    expect(first).toHaveTextContent(/waiting for your machine/i);
    expect(second).toHaveTextContent("Attic is online.");
  });

  it("asks at most every five seconds, and never while the page is hidden", async () => {
    render(<AddMachine initialSystem="mac" installation={IOGRID} />);
    await click(/get the command/i);
    await pass(4_900);
    expect(polls()).toBe(0);
    await pass(100);
    expect(polls()).toBe(1);

    setHidden(true);
    await pass(60_000);
    expect(polls()).toBe(1);

    // Visible again: at once, but switching to and fro does not ask faster.
    setHidden(false);
    await pass(0);
    expect(polls()).toBe(2);
    setHidden(true);
    setHidden(false);
    await pass(4_000);
    expect(polls()).toBe(2);
  });

  it("sees a machine whose command was started in the last minute", async () => {
    render(<AddMachine initialSystem="mac" installation={IOGRID} />);
    await click(/get the command/i);
    await pass(HALF_HOUR + 5_000);
    const box = screen.getByTestId("machine-status");
    expect(screen.queryByTestId("install-command")).toBeNull();
    expect(box).toHaveTextContent(
      "The time to start the command is over. If it is running already, the machine still appears here.",
    );

    // The installer uses the code last, up to five minutes later.
    await pass(4 * 60_000);
    states.id1 = { state: "paired", name: "Attic" };
    await pass(5_000);
    expect(box).toHaveTextContent(/^Attic is connected to your account\. Waiting/);
    await pass(60_000);
    states.id1.state = "online";
    await pass(5_000);
    expect(box).toHaveTextContent("Attic is online.");
  });

  it("stops when the command has expired and offers a new one", async () => {
    render(<AddMachine initialSystem="mac" installation={IOGRID} />);
    await click(/get the command/i);
    await pass(HALF_HOUR - 2_000);
    expect(screen.getByTestId("install-command")).toBeInTheDocument();
    await pass(5 * 60_000);
    states.id1.state = "expired";
    await pass(7_000);
    expect(screen.getByTestId("machine-status")).toHaveTextContent(
      "The command has expired. No machine has used it.",
    );
    expect(screen.queryByTestId("install-command")).toBeNull();
    const before = polls();
    await pass(60_000);
    expect(polls()).toBe(before);

    await click(/get a new command/i);
    expect(screen.getByTestId("install-command")).toHaveTextContent("token2");
    expect(screen.getByTestId("machine-status")).toHaveTextContent(/waiting/i);
    expect(
      screen.getByRole("heading", { name: /run this command/i }),
    ).toHaveFocus();
  });

  it("at the end names a machine that has not reported in", async () => {
    render(<AddMachine initialSystem="mac" installation={IOGRID} />);
    await click(/get the command/i);
    states.id1 = { state: "paired", name: "Attic" };
    await pass(HALF_HOUR + GRACE_MS + 5_000);
    expect(screen.getByTestId("machine-status")).toHaveTextContent(
      /^Attic is connected to your account, but the program on it has not reported in yet/,
    );
    const before = polls();
    await pass(60_000);
    expect(polls()).toBe(before);
  });

  it("finds out what happened while the page was hidden", async () => {
    render(<AddMachine initialSystem="mac" installation={IOGRID} />);
    await click(/get the command/i);
    setHidden(true);
    await pass(HALF_HOUR + 60_000);
    expect(polls()).toBe(0);
    expect(screen.queryByTestId("install-command")).toBeNull();
    states.id1 = { state: "online", name: "Attic" };
    setHidden(false);
    await pass(0);
    expect(screen.getByTestId("machine-status")).toHaveTextContent(
      "Attic is online.",
    );
  });

  it("gives up a request that is never answered, and expires on time", async () => {
    render(<AddMachine initialSystem="mac" installation={IOGRID} />);
    await click(/get the command/i);
    silent = true;
    await pass(5_000);
    expect(polls()).toBe(1);
    await pass(8_000);
    const box = screen.getByTestId("machine-status");
    expect(box).toHaveTextContent(/does not answer at the moment/i);
    await pass(1); // due at once, which fake timers make one millisecond
    expect(polls()).toBe(2);

    await pass(HALF_HOUR - 13_000);
    expect(screen.queryByTestId("install-command")).toBeNull();
    await pass(GRACE_MS + 8_000);
    expect(box).toHaveTextContent(/could not find out whether a machine/i);
    const before = polls();
    await pass(60_000);
    expect(polls()).toBe(before);
  });

  it("keeps looking after a failed request", async () => {
    render(<AddMachine initialSystem="mac" installation={IOGRID} />);
    await click(/get the command/i);
    status.GET = 503;
    await pass(5_000);
    const box = screen.getByTestId("machine-status");
    expect(box).toHaveTextContent(/does not answer at the moment/i);
    delete status.GET;
    await pass(5_000);
    expect(box).not.toHaveTextContent(/does not answer/i);
  });

  it("moves the focus on when the command it was in goes away", async () => {
    render(<AddMachine initialSystem="mac" installation={IOGRID} />);
    await click(/get the command/i);
    screen.getByRole("button", { name: /copy the command/i }).focus();
    states.id1 = { state: "online", name: "Attic" };
    await pass(5_000);
    expect(screen.getByRole("heading", { name: "Your machine" })).toHaveFocus();
  });

  it("leaves the focus alone when it is somewhere else", async () => {
    render(<AddMachine initialSystem="mac" installation={IOGRID} />);
    await click(/get the command/i);
    const system = screen.getByRole("radio", { name: "Linux" });
    system.focus();
    states.id1 = { state: "online", name: "Attic" };
    await pass(5_000);
    expect(system).toHaveFocus();
  });

  it("says so when the session has ended while waiting", async () => {
    render(<AddMachine initialSystem="mac" installation={IOGRID} />);
    await click(/get the command/i);
    status.GET = 401;
    await pass(5_000);
    expect(screen.getByRole("link", { name: /sign in again/i })).toHaveAttribute(
      "href",
      "/account?callbackUrl=%2Fonboard",
    );
    expect(screen.getByTestId("install-command")).toBeInTheDocument();
  });

  it.each([
    [401, /you are signed out/i],
    [429, /too many commands/i],
    [503, /could not be made/i],
  ])("explains a refusal with status %i", async (code, text) => {
    status.POST = code;
    render(<AddMachine initialSystem="mac" installation={IOGRID} />);
    await click(/get the command/i);
    expect(screen.getByRole("alert")).toHaveTextContent(text);
    expect(screen.queryByTestId("install-command")).toBeNull();
    expect(screen.getByRole("button", { name: /get the command/i })).toBeEnabled();
  });
});
