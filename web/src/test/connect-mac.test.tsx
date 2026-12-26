/** /connect: a Mac joins without the Terminal (docs/adr/0011-a-mac-joins-without-the-terminal.md). */
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ConnectMac } from "@/app/connect/connect-mac";
import { macDownloadUrl } from "@/lib/hosts";
import { kept, readThisMac, whyNever } from "@/lib/this-mac";

vi.mock("next-auth/react", () => ({ signOut: vi.fn() }));

const SECRET = "ab".repeat(32);
const MACHINE = "11111111-1111-4111-8111-111111111111";
const TOKENS = "/api/v1/provide/pairing-tokens";

/** What the program opens; its own test (connect.rs) holds the same words. */
const facts = (change: Record<string, string> = {}) =>
  `#${new URLSearchParams({
    v: "1",
    s: SECRET,
    name: "Mac mini",
    apple: "1",
    macos: "26",
    memory: "16",
    cpus: "10",
    xcode: "0",
    iphone: "off",
    android: "off",
    free: "212",
    ...change,
  })}`;

let status = 201;
let posts = 0;
/** What the Mac says to the server, once it has said something. */
let cannotBuild: string | undefined;
const leave = vi.fn();

const open = async (hash: string, account: string | null = "a@example.org") => {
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
const wentTo = () => {
  expect(leave).toHaveBeenCalledTimes(1);
  const [door, part] = String(leave.mock.calls[0][0]).split("#");
  return { door, part: Object.fromEntries(new URLSearchParams(part)) };
};

beforeEach(() => {
  localStorage.clear();
  status = 201;
  posts = 0;
  cannotBuild = undefined;
  leave.mockClear();
  // The browser client keeps the first one that it has seen.
  if (!vi.isMockFunction(globalThis.fetch)) {
    globalThis.fetch = vi.fn(async (path: RequestInfo | URL, init?: RequestInit) => {
      if (String(path).endsWith("/dashboard")) {
        return Response.json({ macs: cannotBuild === undefined ? {} : { [MACHINE]: { cannot_build: cannotBuild } } });
      }
      if (init?.method !== "POST") {
        return Response.json({ state: "online", machine: { id: MACHINE, name: "Mac mini (2)" } });
      }
      posts += 1;
      return status === 201
        ? Response.json({ id: "id1", token: "token1", expires_in: 1800 }, { status })
        : Response.json({ code: "x", message: "y" }, { status });
    }) as unknown as typeof fetch;
  }
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllEnvs();
});

describe("what stands behind the #", () => {
  it("is read as the program writes it", () => {
    expect(readThisMac(facts({ machine: MACHINE, iphone: "own" }))).toEqual({
      secret: SECRET,
      name: "Mac mini",
      appleChip: true,
      macos: 26,
      memory: 16,
      processors: 10,
      free: 212,
      xcode: false,
      iphone: "own",
      android: "off",
      machine: MACHINE,
    });
  });

  it("is nothing if it is from somewhere else", () => {
    const changes: Record<string, string>[] = [{ v: "2" }, { s: "short" }, { name: " " }, { memory: "much" }, { iphone: "yes" }];
    for (const change of changes) {
      expect(readThisMac(facts(change)), JSON.stringify(change)).toBeNull();
    }
    expect(readThisMac("")).toBeNull();
    // A stranger can write a name into it, but not a page of text.
    const mac = readThisMac(facts({ name: `call\n\n  this number\u202e ${"9".repeat(200)}` }));
    expect(mac!.name).toMatch(/^call this number 9+$/);
    expect(mac!.name).toHaveLength(64);
    expect(readThisMac(facts({ machine: "../admin" }))!.machine).toBeNull();
  });

  it.each([
    [{ apple: "0" }, "needs an Apple chip, this Mac has none"],
    [{ memory: "8" }, "needs 16 GB of memory, this Mac has 8"],
    [{ macos: "14" }, "needs macOS 15, this Mac has 14"],
    [{ cpus: "4" }, "needs 6 processors, this Mac has 4"],
    [{ free: "3" }, null],
  ])("says what a Mac cannot do: %o", (change, why) => {
    expect(whyNever(readThisMac(facts(change))!)).toBe(why);
  });
});

describe("/connect", () => {
  it("connects the Mac over the Mac, with everything off", async () => {
    await open(facts());
    expect(heading()).toBe("Connect this Mac to a@example.org?");
    expect(document.body).toHaveTextContent("It is the Mac at which you sit now: Mac mini.");
    // Neither the address nor the page keeps the secret.
    expect(window.location.hash).toBe("");
    expect(document.body.innerHTML).not.toContain(SECRET);
    expect(posts, "nobody has pressed anything").toBe(0);
    for (const name of ["iPhone", "Android"]) {
      expect(screen.getByRole("switch", { name })).not.toBeChecked();
    }
    const shared = screen.getByRole("switch", { name: "Your internet connection" });
    expect(shared).toBeDisabled();
    expect(shared).not.toBeChecked();
    expect(shared).toHaveAccessibleDescription(/Not open yet\. .*carries nobody's traffic unless you switch that on/);
    expect(screen.queryByText("Before you say yes")).toBeNull();

    await press("Connect");
    expect(posts).toBe(1);
    expect(wentTo()).toEqual({
      door: "http://127.0.0.1:7777/connect",
      part: { s: SECRET, token: "token1", iphone: "off", android: "off" },
    });

    await open("#connected");
    expect(heading()).toBe("Mac mini is connected");
    expect(document.body).toHaveTextContent("It does nothing for others, so it earns nothing.");
    expect(kept()!.mac.secret, "it has done its work").toBe("");
  });

  it("asks for the yes in the words of the installer, before it connects", async () => {
    await open(facts());
    fireEvent.click(screen.getByRole("switch", { name: "iPhone" }));
    const yes = screen.getByRole("region", { name: "Before you say yes" });
    for (const words of [
      /You get 85% of what a customer pays, that is 0\.425 GRID a minute/,
      /no value today/,
      /Programs of people whom you do not know run on this Mac/,
      /closed virtual machine/,
      /administrator rights/,
    ]) {
      expect(yes).toHaveTextContent(words);
    }
    expect(document.body).toHaveTextContent("It takes up to 85 GB of the disk for good, 125 GB have to be free now");
    await press("Connect");
    expect(wentTo().part).toMatchObject({ iphone: "on", android: "off" });

    await open("#connected");
    expect(document.body).toHaveTextContent(/gets ready by itself.*an hour or more.*Ask there for the check/);
  });

  it("looks for the Mac until it reports in", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    await open(facts());
    await press("Connect");
    await open("#connected");
    expect(screen.getByTestId("machine-status")).toHaveTextContent(/reports in here in a moment/);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(5_000);
    });
    expect(screen.getByTestId("machine-status")).toHaveTextContent("Mac mini (2) is online.");
  });

  it("says why a switch is grey, and lets the Mac join all the same", async () => {
    await open(facts({ memory: "8" }));
    for (const name of ["iPhone", "Android"]) {
      expect(screen.getByRole("switch", { name })).toBeDisabled();
      expect(screen.getByRole("switch", { name })).toHaveAccessibleDescription(
        /Not on this Mac: it needs 16 GB of memory, this Mac has 8\./,
      );
    }
    await press("Connect");
    expect(wentTo().part).toMatchObject({ iphone: "off", android: "off" });
  });

  it("says when there is too little space, and does not forbid it", async () => {
    await open(facts({ free: "60" }));
    expect(screen.getByRole("switch", { name: "iPhone" })).toHaveAccessibleDescription(
      /It needs 125 GB free, and this Mac has 60: make 65 GB free\. Android fits already: it needs only 48 GB\./,
    );
    expect(screen.getByRole("switch", { name: "iPhone" })).toBeEnabled();
    expect(screen.getByRole("switch", { name: "Android" })).not.toHaveAccessibleDescription(/make .* GB free/);

    // With an Xcode of its own it needs less, and here Android does not fit either.
    await open(facts({ free: "30", xcode: "1" }));
    expect(screen.getByRole("switch", { name: "iPhone" })).toHaveAccessibleDescription(
      /It needs 90 GB free, and this Mac has 30: make 60 GB free\. You need not wait/,
    );
    expect(screen.getByRole("switch", { name: "Android" })).toHaveAccessibleDescription(
      /It needs 48 GB free, and this Mac has 30: make 18 GB free\./,
    );
  });

  it("counts down while he makes room", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const later = (ms: number) => act(async () => void (await vi.advanceTimersByTimeAsync(ms)));
    await open(facts({ free: "49" }));
    fireEvent.click(screen.getByRole("switch", { name: "iPhone" }));
    await press("Connect");
    await open("#connected");
    await later(6_000);
    expect(screen.queryByTestId("room"), "the Mac has not said anything yet").toBeNull();
    for (const [says, words] of [
      ["too little space: 49 GB free, 123 GB needed", /needs 123 GB free, and this Mac has 49: make 74 GB free/],
      ["too little space: 102 GB free, 123 GB needed", /make 21 GB free.*new every minute/],
      ["preparing: fetching the image", /There is enough room now/],
    ] as const) {
      cannotBuild = says;
      await later(15_000);
      expect(screen.getByTestId("room")).toHaveTextContent(words);
    }
  });

  it("leaves the owner's own way of building as it is", async () => {
    await open(facts({ iphone: "own" }));
    expect(screen.queryByRole("switch", { name: "iPhone" })).toBeNull();
    expect(screen.getByRole("switch", { name: "Android" })).toBeDisabled();
    await press("Connect");
    expect(wentTo().part).toEqual({ s: SECRET, token: "token1", android: "off" });
  });

  it("changes a Mac that is connected without an account and without a token", async () => {
    await open(facts({ machine: MACHINE, iphone: "on", android: "on", free: "20" }), null);
    expect(heading()).toBe("What may Mac mini do for others?");
    expect(document.body, "its images are there").not.toHaveTextContent("20 GB free");
    fireEvent.click(screen.getByRole("switch", { name: "Android" }));
    await press("Save");
    expect(posts).toBe(0);
    expect(wentTo().part).toEqual({ s: SECRET, token: "", iphone: "on", android: "off" });
    await open("#connected", null);
    expect(heading()).toBe("Saved");
    expect(screen.queryByTestId("machine-status")).toBeNull();
  });

  it("signs in first, and has the Mac when he is back", async () => {
    await open(facts(), null);
    expect(heading()).toBe("Sign in to connect Mac mini");
    const link = screen.getByRole("link", { name: "Sign in" });
    expect(link).toHaveAttribute("href", "/account?callbackUrl=%2Fconnect");
    expect(link.outerHTML).not.toContain(SECRET);
    await open("");
    expect(heading()).toBe("Connect this Mac to a@example.org?");
  });

  it("without a Mac says how one gets here, at any time", async () => {
    await open("");
    expect(heading()).toBe("Connect a Mac");
    expect(document.body).toHaveTextContent(/click the ioGrid icon at the top of the screen.*any other day/);

    // Half an hour is over. The same words, and the icon brings a new secret.
    await open(facts());
    vi.useFakeTimers({ now: Date.now() + 31 * 60_000 });
    cleanup();
    render(<ConnectMac account="a@example.org" leave={leave} />);
    expect(heading()).toBe("Connect a Mac");
    vi.useRealTimers();
    await open(facts());
    expect(heading()).toBe("Connect this Mac to a@example.org?");
  });

  it("says what to do when the browser did not reach the Mac", async () => {
    await open(facts());
    fireEvent.click(screen.getByRole("switch", { name: "Android" }));
    await press("Connect");
    expect(screen.queryByText(/did not reach the Mac/)).toBeNull();
    // Back from the error page of the browser.
    await open("");
    expect(screen.getByRole("alert")).toHaveTextContent(/did not reach the Mac.*with the ioGrid icon/);
    expect(screen.getByRole("link", { name: "the command" })).toHaveAttribute("href", "/onboard#command");
    expect(screen.getByRole("switch", { name: "Android" }), "what he has chosen").toBeChecked();
    expect(screen.getByRole("button", { name: "Connect" })).toBeEnabled();
  });

  it("does not leave when there is no token", async () => {
    for (const [code, words] of [
      [401, /signed out/],
      [429, /too often/],
      [500, /does not answer/],
    ] as const) {
      status = code;
      await open(facts());
      await press("Connect");
      expect(screen.getByRole("alert")).toHaveTextContent(words);
      expect(screen.getByRole("button", { name: "Connect" })).toBeEnabled();
    }
    expect(leave).not.toHaveBeenCalled();
  });

  it("works in a browser that keeps nothing", async () => {
    const no = () => {
      throw new Error("no storage");
    };
    const spies = [
      vi.spyOn(Storage.prototype, "setItem").mockImplementation(no),
      vi.spyOn(Storage.prototype, "getItem").mockImplementation(no),
    ];
    await open(facts());
    await press("Connect");
    expect(wentTo().part.token).toBe("token1");
    leave.mockClear();
    await open("#connected");
    expect(leave).toHaveBeenCalledWith("/provider");
    spies.forEach((s) => s.mockRestore());
  });
});

it("a file for a Mac is offered only at an https address", () => {
  vi.spyOn(console, "error").mockImplementation(() => {});
  for (const [value, url] of [
    ["", ""],
    ["https://releases.example/latest/iogrid.pkg", "https://releases.example/latest/iogrid.pkg"],
    ["http://releases.example/iogrid.pkg", ""],
    ["javascript:alert(1)", ""],
  ]) {
    vi.stubEnv("IOGRID_MAC_DOWNLOAD_URL", value);
    expect(macDownloadUrl()).toBe(url);
  }
});
