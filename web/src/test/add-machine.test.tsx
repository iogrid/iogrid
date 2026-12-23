/** #859 — /onboard: one command, then the machine as soon as it is online. */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";

import { AddMachine } from "@/app/onboard/add-machine";

const LIST = "/api/v1/provide/schedule";
const TOKENS = "/api/v1/provide/pairing-tokens";
const START = Date.parse("2026-12-23T10:00:00Z");
/** The server runs ten minutes ahead of this browser. */
const SKEW = 600_000;

let machines: unknown[];
let status: Record<string, number>;
let calls: string[];
let issued: number;

const serverTime = () => new Date(Date.now() + SKEW).toISOString();
const listCalls = () => calls.filter((c) => c === `GET ${LIST}`).length;

function addMachine(name: string) {
  const now = serverTime();
  const m = {
    id: { value: `id-${name}` },
    displayName: name,
    registeredAt: now,
    lastSeenAt: now,
  };
  machines = [...machines, m];
  return () => {
    machines = machines.map((x) => (x === m ? { ...m, lastSeenAt: serverTime() } : x));
  };
}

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
  machines = [];
  status = {};
  calls = [];
  issued = 0;
  // The memoised browser client binds fetch once, so the stub stays the same
  // function and reads the state above.
  if (!vi.isMockFunction(globalThis.fetch)) {
    globalThis.fetch = vi.fn(async (url: RequestInfo | URL, init?: RequestInit) => {
      const path = String(url);
      calls.push(`${init?.method} ${path}`);
      if (status[path]) {
        return Response.json({ code: "x", message: "y" }, { status: status[path] });
      }
      if (path === TOKENS) {
        issued += 1;
        return Response.json(
          {
            token: `token${issued}`,
            expires_at: new Date(Date.now() + SKEW + 1_800_000).toISOString(),
            expires_in: 1800,
          },
          { status: 201 },
        );
      }
      return Response.json({
        config: null,
        has_provider: machines.length > 0,
        providers: machines,
      });
    }) as unknown as typeof fetch;
  }
});

afterEach(() => {
  setHidden(false);
  vi.useRealTimers();
});

describe("AddMachine", () => {
  it("asks for a token only on request and shows one command per system", async () => {
    render(<AddMachine initialSystem="linux" />);
    await pass(60_000);
    expect(calls).toEqual([]);
    expect(screen.getByRole("radio", { name: "Linux" })).toBeChecked();

    await click(/get the command/i);
    expect(calls).toEqual([`GET ${LIST}`, `POST ${TOKENS}`]);
    expect(screen.getByTestId("install-command")).toHaveTextContent(
      "curl -fsSL https://iogrid.org/install/linux | sudo IOGRID_PAIR_CODE=token1 sh",
    );
    expect(
      screen.getByRole("heading", { name: /run this command/i }),
    ).toHaveFocus();

    // Another system uses the same token.
    fireEvent.click(screen.getByRole("radio", { name: "Windows" }));
    expect(screen.getByTestId("install-command")).toHaveTextContent(
      "$env:IOGRID_PAIR_CODE='token1'; iwr -useb https://iogrid.org/install/win | iex",
    );
    expect(issued).toBe(1);
  });

  it("copies the command", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.assign(navigator, { clipboard: { writeText } });
    render(<AddMachine initialSystem="mac" />);
    await click(/get the command/i);
    await click(/copy the command/i);
    expect(writeText).toHaveBeenCalledWith(
      "curl -fsSL https://iogrid.org/install/mac | IOGRID_PAIR_CODE=token1 sh",
    );
    expect(screen.getByRole("button", { name: "Copied" })).toBeInTheDocument();
  });

  it("shows the machine when it is online and then stops asking", async () => {
    render(<AddMachine initialSystem="mac" />);
    await click(/get the command/i);
    const box = screen.getByTestId("machine-status");
    expect(box).toHaveTextContent(/waiting for your machine/i);

    const heartbeat = addMachine("Studio Mac");
    await pass(5_000);
    expect(box).toHaveTextContent(/Studio Mac belongs to your account now/);

    heartbeat();
    await pass(5_000);
    expect(box).toHaveTextContent("Studio Mac is online.");
    expect(screen.queryByTestId("install-command")).toBeNull();
    expect(screen.getByRole("link", { name: /see your machines/i })).toHaveAttribute(
      "href",
      "/provider",
    );

    const before = listCalls();
    await pass(60_000);
    expect(listCalls()).toBe(before);
  });

  it("asks at most every five seconds, and never while the page is hidden", async () => {
    render(<AddMachine initialSystem="mac" />);
    await click(/get the command/i);
    expect(listCalls()).toBe(1);
    await pass(4_900);
    expect(listCalls()).toBe(1);
    await pass(100);
    expect(listCalls()).toBe(2);

    setHidden(true);
    await pass(60_000);
    expect(listCalls()).toBe(2);

    // Visible again: at once, but switching to and fro does not ask faster.
    setHidden(false);
    await pass(0);
    expect(listCalls()).toBe(3);
    setHidden(true);
    setHidden(false);
    await pass(4_000);
    expect(listCalls()).toBe(3);
  });

  it("stops when the token has expired and offers a new command", async () => {
    render(<AddMachine initialSystem="mac" />);
    await click(/get the command/i);
    await pass(1_805_000);
    expect(screen.getByTestId("machine-status")).toHaveTextContent(
      /the command has expired/i,
    );
    expect(screen.queryByTestId("install-command")).toBeNull();
    const before = listCalls();
    await pass(60_000);
    expect(listCalls()).toBe(before);

    await click(/get a new command/i);
    expect(screen.getByTestId("install-command")).toHaveTextContent("token2");
    expect(screen.getByTestId("machine-status")).toHaveTextContent(/waiting/i);
    expect(
      screen.getByRole("heading", { name: /run this command/i }),
    ).toHaveFocus();
  });

  it("keeps looking while the list cannot be read", async () => {
    render(<AddMachine initialSystem="mac" />);
    await click(/get the command/i);
    status[LIST] = 503;
    await pass(5_000);
    const box = screen.getByTestId("machine-status");
    expect(box).toHaveTextContent(/cannot be read at the moment/i);
    delete status[LIST];
    await pass(5_000);
    expect(box).not.toHaveTextContent(/cannot be read/i);
  });

  it("says so when the session has ended while waiting", async () => {
    render(<AddMachine initialSystem="mac" />);
    await click(/get the command/i);
    status[LIST] = 401;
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
    status[TOKENS] = code;
    render(<AddMachine initialSystem="mac" />);
    await click(/get the command/i);
    expect(screen.getByRole("alert")).toHaveTextContent(text);
    expect(screen.queryByTestId("install-command")).toBeNull();
    expect(screen.getByRole("button", { name: /get the command/i })).toBeEnabled();
  });
});
