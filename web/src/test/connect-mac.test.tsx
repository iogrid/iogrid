/** /connect: a Mac joins without the Terminal (docs/adr/0011-a-mac-joins-without-the-terminal.md). */
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ConnectMac } from "@/app/connect/connect-mac";
import { OWNER_PHONE } from "@/content/products";
import { macDownloadUrl } from "@/lib/hosts";
import { kept, onAMac, readThisMac, whatItLacks } from "@/lib/this-mac";

const refresh = vi.hoisted(() => vi.fn());
vi.mock("next-auth/react", () => ({ signOut: vi.fn() }));
vi.mock("next/navigation", () => ({ useRouter: () => ({ refresh }) }));

const IPHONE = "iPhones and builds";
const ANDROID = "Android phones and builds";
/** With nothing switched on, and with something. */
const LATER = "Connect it, and choose later";
const CONNECT = "Connect it";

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
let code = "x";
let posts = 0;
/** What the page has sent for a token. */
let asked: unknown;
/** The machines of the account, or null: the server does not say. */
let machines: string[] | null;
/** The kinds of work that ioGrid holds these computers to, if it does. */
let held: string[] | undefined;
/** How many builds and phones run on MACHINE. */
let runs = 0;
/** What the Mac says to the server, once it has said something. */
let cannotBuild: string | undefined;
/** What stands at /api/v1/vpn/home, and at /api/v1/vpn/shares. */
let vpn: object;
let shares: object;
const leave = vi.fn();

const of = (email: string) => ({ id: `id of ${email}`, email });

/** The device of the browser. */
const on = (platform: string, fingers = 0) => {
  vi.stubGlobal("navigator", { platform, maxTouchPoints: fingers });
};

const open = async (hash: string, account: string | null = "a@example.org") => {
  cleanup();
  window.history.replaceState(null, "", `/connect${hash}`);
  render(<ConnectMac account={account === null ? null : of(account)} leave={leave} />);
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
  code = "x";
  posts = 0;
  machines = [MACHINE];
  held = undefined;
  runs = 0;
  cannotBuild = undefined;
  vpn = { on: false };
  shares = { on: false };
  leave.mockClear();
  refresh.mockClear();
  on("MacIntel");
  // The browser client keeps the first one that it has seen.
  if (!vi.isMockFunction(globalThis.fetch)) {
    globalThis.fetch = vi.fn(async (path: RequestInfo | URL, init?: RequestInit) => {
      if (String(path).endsWith("/dashboard")) {
        if (!machines) return Response.json({ code: "x", message: "y" }, { status: 503 });
        return Response.json({
          providers: machines.map((value) => ({ id: { value }, ...(held && { onlyKinds: { kinds: held } }) })),
          macs: cannotBuild === undefined ? {} : { [MACHINE]: { cannot_build: cannotBuild } },
          running: Array.from({ length: runs }, () => ({ provider_id: MACHINE })),
        });
      }
      if (String(path).endsWith("/vpn/home")) return Response.json(vpn);
      if (String(path).endsWith("/vpn/shares")) return Response.json(shares);
      if (init?.method !== "POST") {
        return Response.json({ state: "online", machine: { id: MACHINE, name: "Mac mini (2)" } });
      }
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
  vi.unstubAllEnvs();
  vi.unstubAllGlobals();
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
      onlyPhones: false,
      machine: MACHINE,
    });
    expect(readThisMac(facts({ own: "on" }))!.own).toBe("on");
    expect(readThisMac(facts({ own: "yes" }))!.own, "as if it had said nothing").toBeUndefined();
    expect(readThisMac(facts({ only: "phones" }))!.onlyPhones).toBe(true);
  });

  it("is nothing if it is from somewhere else", () => {
    const changes: Record<string, string>[] = [{ v: "2" }, { s: "short" }, { memory: "much" }, { iphone: "yes" }];
    for (const change of changes) {
      expect(readThisMac(facts(change)), JSON.stringify(change)).toBeNull();
    }
    expect(readThisMac("")).toBeNull();
    // A stranger can write a name into it, but not a page of text.
    const mac = readThisMac(facts({ name: `call\n\n  this number\u202e ${"9".repeat(200)}` }));
    expect(mac!.name).toMatch(/^call this number 9+$/);
    expect(mac!.name).toHaveLength(64);
    expect(readThisMac(facts({ machine: "../admin" }))!.machine).toBeNull();
    expect(readThisMac(facts({ name: " " }))!.name, "one without a name joins too").toBe("Mac");
  });

  it.each([
    [{ apple: "0" }, "an Apple chip, and this Mac has none"],
    [{ memory: "7" }, "8 GB of memory, and this Mac has 7"],
    [{ memory: "8" }, null],
    [{ macos: "14" }, "macOS 15 or newer, and this Mac has 14"],
    [{ cpus: "4" }, "6 processors, and this Mac has 4"],
    [{ free: "3" }, null],
  ])("says what a Mac cannot do: %o", (change, why) => {
    expect(whatItLacks(readThisMac(facts(change))!)).toBe(why);
  });
});

describe("/connect", () => {
  it("connects the Mac over the Mac, with everything off", async () => {
    await open(facts());
    expect(heading()).toBe("Connect this Mac?");
    expect(document.body).toHaveTextContent("to the account a@example.org.");
    expect(document.body).toHaveTextContent("“Mac mini”, at which you sit now, to the account a@example.org.");
    // Neither the address nor the page keeps the secret.
    expect(window.location.hash).toBe("");
    expect(document.body.innerHTML).not.toContain(SECRET);
    expect(posts, "nobody has pressed anything").toBe(0);
    for (const name of [IPHONE, ANDROID]) {
      expect(screen.getByRole("switch", { name })).not.toBeChecked();
    }
    // The third one is not open: a word, and no switch that does nothing.
    expect(screen.getAllByRole("switch")).toHaveLength(2);
    expect(document.body).toHaveTextContent("Your internet, for othersNot open yet. It stays off until you switch it on yourself.");
    expect(document.body).toHaveTextContent(/carries nobody's traffic unless you switch that on/);
    expect(screen.queryByText("Before you say yes")).toBeNull();

    await press(LATER);
    expect(posts).toBe(1);
    expect(asked).toEqual({ account_id: "id of a@example.org" });
    expect(wentTo()).toEqual({
      door: "http://127.0.0.1:7777/connect",
      part: { s: SECRET, token: "token1", iphone: "off", android: "off" },
    });

    await open("#connected");
    expect(heading()).toBe("Mac mini is connected");
    expect(document.body).toHaveTextContent("It is in your account a@example.org.");
    expect(document.body).toHaveTextContent(/It does nothing for others, so it earns nothing\..*iogridd connect/);
    expect(screen.queryByTestId("last-customers")).toBeNull();
    expect(kept(), "it has done its work").toMatchObject({ mac: { secret: "" }, done: true });
  });

  it("asks for the yes in the words of the installer, before it connects", async () => {
    await open(facts());
    // What it takes and brings stands there before he chooses.
    expect(screen.getByRole("switch", { name: ANDROID })).toHaveAccessibleDescription("Uses 5 GB of the disk. Earns up to 0.425 GRID a minute.");
    expect(screen.getByRole("switch", { name: IPHONE })).toHaveAccessibleDescription(
      "Uses up to 85 GB of the disk, 212 are free. Earns up to 0.425 GRID a minute.",
    );
    expect(document.body).toHaveTextContent(`A build brings you 0.425 GRID a minute. A phone brings you ${OWNER_PHONE}.`);
    fireEvent.click(screen.getByRole("switch", { name: IPHONE }));
    const yes = screen.getByRole("region", { name: "Before you say yes" });
    for (const words of [
      /You get 85% of what is paid for the minutes/,
      /no value today/,
      /Programs of people whom you do not know run on this Mac/,
      /closed virtual machine/,
      /administrator rights/,
    ]) {
      expect(yes).toHaveTextContent(words);
    }
    expect(yes).toHaveTextContent("iPhones: It takes up to 85 GB of the disk for good, 125 GB have to be free now");
    expect(yes).not.toHaveTextContent("Rosetta");
    fireEvent.click(screen.getByRole("switch", { name: ANDROID }));
    expect(yes).toHaveTextContent(/Android: It takes 5 GB of the disk for good.*Rosetta is installed with it, under Apple's licence/);
    fireEvent.click(screen.getByRole("switch", { name: ANDROID }));
    await press(CONNECT);
    expect(wentTo().part).toMatchObject({ iphone: "on", android: "off" });

    await open("#connected");
    expect(document.body).toHaveTextContent(/gets ready by itself.*an hour or more.*Ask there for our look at it/);
  });

  it("looks for the Mac until it reports in", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    await open(facts());
    await press(LATER);
    await open("#connected");
    expect(screen.getByTestId("machine-status")).toHaveTextContent(/We wait for its first sign, in a moment/);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(5_000);
    });
    expect(screen.getByTestId("machine-status")).toHaveTextContent("Mac mini (2) has given its first sign.");
  });

  it("says what a Mac cannot do, in one line and without a switch, and lets it join all the same", async () => {
    // One that has something on can still switch it off.
    await open(facts({ macos: "14", iphone: "on" }));
    expect(screen.getByRole("switch", { name: IPHONE })).toBeEnabled();
    expect(screen.getByRole("switch", { name: ANDROID })).toBeDisabled();
    expect(screen.getByRole("switch", { name: ANDROID })).toHaveAccessibleDescription("Not on this Mac: it needs macOS 15 or newer, and this Mac has 14.");

    await open(facts({ macos: "14" }));
    expect(screen.queryByRole("switch")).toBeNull();
    expect(document.body).toHaveTextContent("Phones and app buildsThey need macOS 15 or newer, and this Mac has 14.Not on this one");
    await press(CONNECT);
    expect(wentTo().part).toMatchObject({ iphone: "off", android: "off" });
    expect(document.body, "what it cannot earn").not.toHaveTextContent("GRID a minute");
    const ready = "Building apps and running phones needs macOS 15 or newer, and this Mac has 14. It is ready for sharing its network;";
    expect(document.body).toHaveTextContent(ready);

    await open("#connected");
    expect(document.body).toHaveTextContent(ready);
    expect(document.body).not.toHaveTextContent("It does nothing for others");
  });

  describe("a Mac with 8 GB", () => {
    const RUNS = "This Mac has 8 GB: it runs Android phones. Building apps and iPhones need 16.";
    const PHONES = "Android phones";

    it("is offered Android phones alone", async () => {
      await open(facts({ memory: "8", only: "phones" }));
      expect(document.body).toHaveTextContent(RUNS);
      expect(screen.getAllByRole("switch").map((s) => s.getAttribute("aria-label"))).toEqual([PHONES]);
      const one = screen.getByRole("switch", { name: PHONES });
      expect(one).not.toBeChecked();
      expect(one).toHaveAccessibleDescription(
        "Uses 5 GB of the disk, and 4 of its 8 GB of memory while a phone runs. Earns up to 0.425 GRID a minute.",
      );
      expect(document.body).not.toHaveTextContent(/sharing its network|A build brings/);
      expect(document.body).toHaveTextContent(`A phone brings you ${OWNER_PHONE}.`);

      fireEvent.click(one);
      const yes = screen.getByRole("region", { name: "Before you say yes" });
      expect(yes).toHaveTextContent(/it takes 4 GB of memory and up to 4 processors\. One runs at a time/);
      expect(yes).toHaveTextContent(/It takes 5 GB of the disk for good.*Rosetta/);
      expect(yes).not.toHaveTextContent(/8 GB of memory|a build|Private apps/);
      await press(CONNECT);
      expect(wentTo().part).toMatchObject({ token: "token1", iphone: "off", android: "on" });
      await open("#connected");
      expect(document.body).toHaveTextContent(/gets ready by itself.*an hour or more/);
    });

    it("may stay without them", async () => {
      await open(facts({ memory: "8", only: "phones" }));
      await press(LATER);
      await open("#connected");
      expect(document.body).toHaveTextContent(/It does nothing for others, so it earns nothing\..*iogridd connect/);
      expect(document.body).not.toHaveTextContent("sharing its network");
    });

    it("never gets an iPhone, also when its settings speak of one", async () => {
      await open(facts({ memory: "8", only: "phones", machine: MACHINE, iphone: "on", android: "on" }));
      expect(screen.getAllByRole("switch")).toHaveLength(1);
      await press("Save");
      expect(wentTo().part).toMatchObject({ iphone: "off", android: "on" });
      await open("#connected");
      expect(screen.queryByTestId("last-customers"), "none ever ran there").toBeNull();
    });

    it("hears that its program is too old for that, and joins all the same", async () => {
      await open(facts({ memory: "8" }));
      expect(document.body).toHaveTextContent(RUNS);
      const one = screen.getByRole("switch", { name: PHONES });
      expect(one).toBeDisabled();
      expect(one).toHaveAccessibleDescription(
        "Not yet: the program on it has to be version 0.1.9 or newer. Connect it, and its page says when that is there for it. Then open this page again.",
      );
      await press(CONNECT);
      expect(wentTo().part).toMatchObject({ iphone: "off", android: "off" });
      await open("#connected");
      expect(document.body).toHaveTextContent(`${RUNS} For that the program on it has to be version 0.1.9 or newer. Its page says when that is there for it; then open`);
    });

    it.each([undefined, "phones"])("that builds for its owner without a virtual machine hears why not, whatever its version: %s", async (only) => {
      await open(facts({ memory: "8", iphone: "own", ...(only && { only }) }));
      expect(screen.getByRole("switch", { name: PHONES })).toHaveAccessibleDescription(
        "Not on this Mac: this Mac builds your own iPhone apps without a virtual machine, and Android needs the other way.",
      );
      expect(document.body).not.toHaveTextContent("0.1.9");
    });
  });

  it("says when there is too little space, and does not forbid it", async () => {
    await open(facts({ free: "60" }));
    expect(screen.getByRole("switch", { name: IPHONE })).toHaveAccessibleDescription(
      /It needs 125 GB free, and this Mac has 60: make 65 GB free\. Android fits already: it needs only 45 GB\./,
    );
    expect(screen.getByRole("switch", { name: IPHONE })).toBeEnabled();
    expect(screen.getByRole("switch", { name: ANDROID })).not.toHaveAccessibleDescription(/make .* GB free/);

    // With an Xcode of its own it needs less, and here Android does not fit either.
    await open(facts({ free: "30", xcode: "1" }));
    expect(screen.getByRole("switch", { name: IPHONE })).toHaveAccessibleDescription(
      /It needs 90 GB free, and this Mac has 30: make 60 GB free\. You need not wait/,
    );
    expect(screen.getByRole("switch", { name: ANDROID })).toHaveAccessibleDescription(
      /It needs 45 GB free, and this Mac has 30: make 15 GB free\./,
    );
  });

  it("counts down while he makes room", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const later = (ms: number) => act(async () => void (await vi.advanceTimersByTimeAsync(ms)));
    await open(facts({ free: "49" }));
    fireEvent.click(screen.getByRole("switch", { name: IPHONE }));
    await press(CONNECT);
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

  it("offers a Mac that was added for one kind of work no switch for another", async () => {
    held = ["WORKLOAD_TYPE_IOS_BUILD"];
    await open(facts({ machine: MACHINE }));
    expect(screen.getByText(/^This Mac was added for iPhone builds and nothing else/)).toBeInTheDocument();
    expect(screen.getByRole("switch", { name: "iPhone builds" })).toBeEnabled();
    const android = screen.getByRole("switch", { name: "Android builds" });
    expect(android).toBeDisabled();
    expect(android).toHaveAccessibleDescription("Not on this Mac: it was not added for that.");

    // What was on before the limit can still be switched off.
    await open(facts({ machine: MACHINE, android: "on" }));
    expect(screen.getByRole("switch", { name: "Android builds" })).toBeEnabled();

    held = [];
    await open(facts({ machine: MACHINE }));
    expect(screen.getByText(/^This Mac may do nothing for others/)).toBeInTheDocument();
    expect(screen.getByRole("switch", { name: "iPhone builds" })).toBeDisabled();
  });

  it("leaves the owner's own way of building as it is", async () => {
    await open(facts({ iphone: "own" }));
    expect(screen.queryByRole("switch", { name: IPHONE })).toBeNull();
    expect(screen.getByRole("switch", { name: ANDROID })).toBeDisabled();
    await press(CONNECT);
    expect(wentTo().part).toEqual({ s: SECRET, token: "token1", android: "off" });
  });

  it("changes a Mac that is connected without a token", async () => {
    await open(facts({ machine: MACHINE, iphone: "on", android: "on", free: "20" }), null);
    expect(heading()).toBe("Sign in to change Mac mini");
    await open("");
    expect(heading()).toBe("What may Mac mini do for others?");
    expect(document.body).toHaveTextContent("It is in your account a@example.org.");
    expect(document.body, "its images are there").not.toHaveTextContent("20 GB free");
    fireEvent.click(screen.getByRole("switch", { name: ANDROID }));
    await press("Save");
    expect(posts).toBe(0);
    expect(wentTo().part).toEqual({ s: SECRET, token: "", iphone: "on", android: "off" });
    runs = 2;
    await open("#connected");
    expect(heading()).toBe("Saved");
    expect(document.body).toHaveTextContent("It is in your account a@example.org.");
    expect(screen.queryByTestId("machine-status")).toBeNull();
    // What he has switched off is not off yet.
    expect(screen.getByTestId("last-customers")).toHaveTextContent(
      /It stops when the last one on it has ended\. ?2 orders are still on\./,
    );
  });

  describe("shares his internet with people at our VPN", () => {
    const NAME = "Share my internet";
    const KNOWS = { share: "off", mbits: "20", gb: "100", machine: MACHINE };
    const its = (more: object = {}) => ({ on: true, computers: [{ id: MACHINE, offered: true, state: "off", takes: 0, guests: 0, ...more }] });
    const line = () => screen.getByText(NAME).closest("li")!;

    it.each<[string, object, Record<string, string>, string | null, RegExp]>([
      ["the program knows nothing of it", its(), { machine: MACHINE }, null, /needs the next version of the program/],
      ["the Mac is not connected", its(), { share: "off", mbits: "20", gb: "100" }, null, /Connect this Mac first/],
      ["the law there does not allow it", its({ offered: false }), KNOWS, null, /the law there forbids it or asks for a permit, or we do not know the country/],
      ["we do not know this Mac yet", { on: true, computers: [] }, KNOWS, null, /We do not know yet where this Mac is/],
      ["it was added for other work", { on: true, computers: [] }, KNOWS, "ANDROID_BUILD", /added for other work.*Not on this one/],
    ])("not while %s", async (_, answer, more, kinds, words) => {
      shares = answer;
      if (kinds) held = [`WORKLOAD_TYPE_${kinds}`];
      await open(facts(more));
      expect(screen.queryByRole("switch", { name: NAME })).toBeNull();
      expect(line()).toHaveTextContent(words);
    });

    it.each([["it is not open", { on: false }], ["nobody answers", { code: "x" }]])("and reads nothing of them while %s", async (_, answer) => {
      shares = answer;
      await open(facts(KNOWS));
      expect(screen.queryByText(NAME)).toBeNull();
      expect(document.body).not.toHaveTextContent("People at our VPN");
      expect(screen.getByText("Your internet, for others").closest("li")).toHaveTextContent("Not open yet. It stays off until you switch it on yourself.");
    });

    it("only after he has read what it means, with the limits that he chooses", async () => {
      shares = its();
      await open(facts(KNOWS));
      expect(screen.getByRole("switch", { name: NAME })).not.toBeChecked();
      expect(screen.queryByText("Before you share your internet")).toBeNull();
      fireEvent.click(screen.getByRole("switch", { name: NAME }));
      const card = screen.getByText("Before you share your internet").closest("section")!;
      expect(card).toHaveTextContent("Websites see the address of your home");
      expect(card).toHaveTextContent("at most 20 Mbit/s and 100 GB in a month");
      fireEvent.change(screen.getByLabelText("How much in a month"), { target: { value: "500" } });
      expect(card).toHaveTextContent("at most 20 Mbit/s and 500 GB in a month");
      await press("Save");
      expect(wentTo().part).toMatchObject({ share: "on", gb: "500" });
      expect(wentTo().part).not.toHaveProperty("mbits");
    });

    it("and says once more that he has to choose when he had it on before the last update", async () => {
      shares = its();
      await open(facts(KNOWS));
      expect(line()).not.toHaveTextContent("once more");
      await open(facts({ ...KNOWS, again: "share" }));
      expect(line()).toHaveTextContent("It was on before the last update. Now you read first what it means, so it asks you once more.");
      fireEvent.click(screen.getByRole("switch", { name: NAME }));
      expect(line()).not.toHaveTextContent("once more");
      expect(screen.getByText("Before you share your internet")).toBeInTheDocument();
    });

    it("and nothing is said of it when he changes something else", async () => {
      shares = its({ state: "on", takes: 5 });
      await open(facts({ ...KNOWS, share: "on", mbits: "35" }));
      expect(screen.getByRole("switch", { name: NAME })).toBeChecked();
      expect(screen.getByLabelText("How fast, all of them together"), "one that was set in the command line").toHaveValue("35");
      await press("Save");
      for (const name of ["share", "mbits", "gb"]) expect(wentTo().part).not.toHaveProperty(name);
    });

    it("until he switches it off, also when it is offered no more", async () => {
      await open(facts({ ...KNOWS, share: "on" }));
      fireEvent.click(screen.getByRole("switch", { name: NAME }));
      await press("Save");
      expect(wentTo().part).toMatchObject({ share: "off" });
    });

    it("but not for the yes that somebody gave in another account", async () => {
      shares = its();
      machines = [];
      await open(facts({ ...KNOWS, share: "on" }));
      expect(screen.queryByRole("switch", { name: NAME })).toBeNull();
    });
  });

  describe("lets his own iPhone out through it", () => {
    const OWN = "Your own iPhone, through this internet";
    const own = () => screen.queryByRole("switch", { name: OWN });

    it("while that is open, and with a program that knows of it", async () => {
      const none = [
        [{ on: false }, { own: "off" }],
        [{ on: true }, {}],
        [{ on: true, computers: [{ id: MACHINE, offered: false }] }, { own: "off", machine: MACHINE }],
      ] as const;
      for (const [is, says] of none) {
        vpn = is;
        await open(facts(says));
        expect(own(), JSON.stringify([is, says])).toBeNull();
      }
      await press("Save");
      expect(wentTo().part, "nothing was asked, so nothing is said").toEqual({ s: SECRET, token: "", iphone: "off", android: "off" });
    });

    it("off, until he switches it on", async () => {
      vpn = { on: true, not_offered_in: [], computers: [] };
      await open(facts({ own: "off" }));
      expect(own()).not.toBeChecked();
      expect(own()!.closest("li")).toHaveTextContent("Only for you.");
      fireEvent.click(own()!);
      await press(CONNECT);
      expect(wentTo().part).toMatchObject({ token: "token1", iphone: "off", android: "off", own: "on" });
      await open("#connected");
      expect(screen.getByRole("link", { name: "Add your iPhone" })).toHaveAttribute("href", "/use/vpn");
    });

    it("and what he has said is not said again by the page", async () => {
      vpn = { on: true };
      await open(facts({ own: "on", machine: MACHINE }));
      expect(own()).toBeChecked();
      await press("Save");
      expect(wentTo().part).not.toHaveProperty("own");
      leave.mockClear();
      // Somewhere else it can still be switched off.
      vpn = { on: true, computers: [{ id: MACHINE, offered: false }] };
      await open(facts({ own: "on", machine: MACHINE }));
      fireEvent.click(own()!);
      await press("Save");
      expect(wentTo().part).toMatchObject({ own: "off" });
      await open("#connected");
      expect(screen.queryByRole("link", { name: "Add your iPhone" })).toBeNull();
    });

    it("anew in another account", async () => {
      vpn = { on: true };
      machines = [];
      await open(facts({ own: "on", machine: MACHINE }));
      expect(heading()).toBe("Connect this Mac?");
      expect(own(), "somebody else has said yes").not.toBeChecked();
      await press(LATER);
      expect(wentTo().part).not.toHaveProperty("own");
    });
  });

  describe("stays awake on its charger when it takes builds", () => {
    const awake = () => screen.queryByRole("switch", { name: "Stay awake on the charger" });
    const phones = () => fireEvent.click(screen.getByRole("switch", { name: ANDROID }));

    it("and its owner reads it where he switches them on, and says no there", async () => {
      await open(facts({ awake: "on" }));
      expect(awake(), "it takes none").toBeNull();
      phones();
      expect(awake()).toBeChecked();
      expect(awake()!.closest("li")).toHaveTextContent("A Mac that sleeps hears of no order. While it is plugged in it stays awake by itself");
      fireEvent.click(awake()!);
      expect(awake()!.closest("li")).toHaveTextContent("This Mac may sleep, and hears of no order then.");
      await press(CONNECT);
      expect(wentTo().part).toMatchObject({ android: "on", awake: "off" });
      await open("#connected");
      expect(document.body).toHaveTextContent("It may sleep now, as you have said, and hears of no order then.");
    });

    it("and what he has not said is not said by the page", async () => {
      await open(facts({ awake: "on" }));
      phones();
      fireEvent.click(awake()!);
      fireEvent.click(awake()!);
      await press(CONNECT);
      expect(wentTo().part).not.toHaveProperty("awake");
    });

    it("again, when he takes his no back", async () => {
      await open(facts({ awake: "off", android: "on", machine: MACHINE }));
      expect(awake()).not.toBeChecked();
      fireEvent.click(awake()!);
      await press("Save");
      expect(wentTo().part).toMatchObject({ awake: "on" });
    });

    it("and a program that cannot be told here has another way", async () => {
      await open(facts());
      phones();
      expect(awake()).toBeNull();
      expect(document.body).toHaveTextContent("To let it sleep, run this in its Terminal: iogridd services");
      await press(CONNECT);
      expect(wentTo().part).not.toHaveProperty("awake");
    });
  });

  it("says when the last customer has ended", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    runs = 1;
    await open(facts({ machine: MACHINE, iphone: "on" }));
    fireEvent.click(screen.getByRole("switch", { name: IPHONE }));
    await press("Save");
    await open("#connected");
    expect(screen.getByTestId("last-customers")).toHaveTextContent("1 order is still on.");
    expect(document.body).toHaveTextContent("After that it does nothing for others");
    runs = 0;
    await act(async () => void (await vi.advanceTimersByTimeAsync(15_000)));
    expect(screen.getByTestId("last-customers")).toHaveTextContent("Nobody works on it now.");
  });

  it("connects a Mac again that is in no account, or not in this one", async () => {
    machines = ["22222222-2222-4222-8222-222222222222"];
    await open(facts({ machine: MACHINE, iphone: "on" }));
    expect(heading()).toBe("Connect this Mac?");
    expect(document.body).toHaveTextContent("to the account a@example.org.");
    expect(document.body).toHaveTextContent("It was connected before, but it is not among your computers now.");
    await press(CONNECT);
    expect(posts).toBe(1);
    expect(wentTo().part).toMatchObject({ token: "token1", iphone: "on" });
    await open("#connected");
    expect(heading()).toBe("Mac mini is connected");
  });

  it("has no address to show for some accounts", async () => {
    await open(facts(), "");
    expect(document.body).toHaveTextContent("at which you sit now, to your account.");
    await press(LATER);
    await open("#connected", "");
    expect(document.body).toHaveTextContent("It is in your account.");
  });

  it("changes a Mac also when the server does not say whose it is", async () => {
    machines = null;
    await open(facts({ machine: MACHINE }));
    expect(heading()).toBe("What may Mac mini do for others?");
    expect(document.body).not.toHaveTextContent("a@example.org");
    await press("Save");
    expect(posts).toBe(0);
    await open("#connected");
    expect(document.body).not.toHaveTextContent("a@example.org");
  });

  it("connects nothing to another account than the one on the page", async () => {
    await open(facts());
    [status, code] = [409, "another_account"];
    await press(LATER);
    expect(leave).not.toHaveBeenCalled();
    expect(refresh).toHaveBeenCalledTimes(1);
    // What the server says then.
    cleanup();
    const { rerender } = render(<ConnectMac account={of("a@example.org")} leave={leave} />);
    await act(async () => {});
    await press(LATER);
    rerender(<ConnectMac account={of("b@example.org")} leave={leave} />);
    expect(document.body).toHaveTextContent("to the account b@example.org.");
    expect(screen.getByRole("alert")).toHaveTextContent(
      "You are signed in as b@example.org now, and this page was made for another account. Nothing was connected.",
    );
    status = 201;
    await press(LATER);
    expect(asked).toEqual({ account_id: "id of b@example.org" });
    expect(leave).toHaveBeenCalledTimes(1);
  });

  it.each([
    ["Windows", "Win32", 0],
    ["a telephone", "iPhone", 5],
    ["an iPad, which says that it is a Mac", "MacIntel", 5],
  ])("connects nothing on %s", async (_, platform, fingers) => {
    on(platform, fingers);
    expect(onAMac()).toBe(false);
    await open(facts());
    expect(heading()).toBe("Open this on the Mac itself");
    expect(document.body.innerHTML).not.toContain(SECRET);
    expect(document.body).not.toHaveTextContent("Mac mini");
    expect(window.location.hash).toBe("");
    expect(kept()).toBeNull();
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("signs in first, and has the Mac when he is back", async () => {
    await open(facts(), null);
    expect(heading()).toBe("Sign in to connect Mac mini");
    const link = screen.getByRole("link", { name: "Sign in" });
    expect(link).toHaveAttribute("href", "/in?to=%2Fconnect");
    expect(link.outerHTML).not.toContain(SECRET);
    await open("");
    expect(heading()).toBe("Connect this Mac?");
    expect(document.body).toHaveTextContent("to the account a@example.org.");
  });

  it("without a Mac says how one gets here, at any time", async () => {
    await open("");
    expect(heading()).toBe("Connect a computer");
    expect(document.body).toHaveTextContent(/click the ioGrid icon at the top of the screen.*iogridd connect.*any other day/);

    // Half an hour is over. The same words, and the icon brings a new secret.
    await open(facts());
    vi.useFakeTimers({ now: Date.now() + 31 * 60_000 });
    cleanup();
    render(<ConnectMac account={of("a@example.org")} leave={leave} />);
    expect(heading()).toBe("Connect a computer");
    vi.useRealTimers();
    await open(facts());
    expect(heading()).toBe("Connect this Mac?");
    expect(document.body).toHaveTextContent("to the account a@example.org.");
  });

  it("says what to do when the browser did not reach the Mac", async () => {
    await open(facts());
    fireEvent.click(screen.getByRole("switch", { name: ANDROID }));
    await press(CONNECT);
    expect(screen.queryByText(/did not reach the Mac/)).toBeNull();
    // Back from the error page of the browser.
    await open("");
    expect(screen.getByRole("alert")).toHaveTextContent(/did not reach the Mac.*click the ioGrid icon/);
    expect(screen.getByRole("link", { name: "the line for the Terminal" })).toHaveAttribute("href", "/macs/new/get?system=mac#command");
    expect(screen.getByRole("switch", { name: ANDROID }), "what he has chosen").toBeChecked();
    expect(screen.getByRole("button", { name: CONNECT })).toBeEnabled();
  });

  it("does not leave when there is no token", async () => {
    for (const [code, words] of [
      [401, /signed out/],
      [429, /too often/],
      [500, /does not answer/],
    ] as const) {
      status = code;
      await open(facts());
      await press(LATER);
      expect(screen.getByRole("alert")).toHaveTextContent(words);
      expect(screen.getByRole("button", { name: LATER })).toBeEnabled();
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
    await press(LATER);
    expect(wentTo().part.token).toBe("token1");
    leave.mockClear();
    await open("#connected");
    expect(leave).toHaveBeenCalledWith("/macs");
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
