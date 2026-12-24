// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const did = vi.hoisted(() => ({
  steps: [] as string[],
  later: [] as Promise<unknown>[],
  headers: new Headers(),
  verify: async () => {},
  send: async () => {},
}));
vi.mock("next/headers", () => ({ headers: async () => did.headers }));
// It reads a file, which takes real time; there are tests of its own for it.
vi.mock("@/lib/workload", () => ({ workloadHeader: async () => ({}) }));
vi.mock("next/server", () => ({
  after: (task: Promise<unknown>) => {
    // Next.js runs a function only when the answer has reached the person.
    expect(task).toBeInstanceOf(Promise);
    did.later.push(task);
  },
}));
vi.mock("nodemailer", () => ({
  createTransport: () => ({
    verify: () => {
      did.steps.push("the mail server is there");
      return did.verify();
    },
  }),
}));
// The mail of NextAuth itself; scripts/test-web-from-files.mjs has the real one.
vi.mock("next-auth/providers/nodemailer", () => ({
  default: () => ({
    sendVerificationRequest: ({ identifier }: { identifier: string }) => {
      did.steps.push(`mail to ${identifier}`);
      return did.send();
    },
  }),
}));

import { mailLink, withLinks } from "@/lib/link-mail";
import { mayMailLink, type Place } from "@/lib/sign-in-mail";

const forever = () => new Promise<never>(() => {});
const administrators = ["boss@example.org"];

/** identity-svc: what it answers to each question, and which questions there were. */
function identity(answers: { before?: number; leaves?: number; failed?: number }) {
  const asked = vi.fn(async (url: string, init: RequestInit) => {
    const { console: atConsole, email, ...rest } = JSON.parse(init.body as string);
    const what = url.replace(/^.*sign-in-mails\/?/, "") || "before";
    did.steps.push([what, email, atConsole ? "console" : "website", ...Object.entries(rest).flat()].join(" "));
    return new Response(null, { status: { before: 204, leaves: 204, failed: 204, ...answers }[what] });
  });
  vi.stubGlobal("fetch", asked);
}

/** As NextAuth does it: the question, then the mail and the database at once. */
async function ask(place: Place, email = "kate@example.org", database: () => Promise<void> = async () => {}) {
  did.headers = new Headers({ "x-forwarded-for": "203.0.113.7" });
  const link = { identifier: email, expires: new Date(), token: "hash" };
  expect(await mayMailLink(email, place)).toBe(true);
  did.later = []; // that is for the time until the mail
  const adapter = withLinks({
    createVerificationToken: async (it) => {
      await database();
      return it;
    },
  });
  const mail = {
    ...link,
    url: "http://localhost/api/auth/callback/nodemailer?token=secret",
    provider: { server: { host: "mail" }, from: "no-reply@example.org" },
  };
  const list = place === "console" ? (address: string) => administrators.includes(address) : undefined;
  await Promise.all([mailLink(place, list)(mail as never), adapter.createVerificationToken!(link)]);
}
const all = (seconds = 60) => vi.advanceTimersByTimeAsync(seconds * 1_000);

let log: ReturnType<typeof vi.spyOn>;
beforeEach(() => {
  vi.useFakeTimers();
  Object.assign(did, { steps: [], later: [], verify: async () => {}, send: async () => {} });
  log = vi.spyOn(console, "error").mockImplementation(() => {});
});
afterEach(() => {
  const said = log.mock.calls.flat().join(" ");
  expect(said).not.toMatch(/@example\.org|secret/);
  log.mockRestore();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});
const said = () => log.mock.calls.flat().join(" ");

describe("a sign-in link", () => {
  it("that is counted leaves after the answer, whoever asks", async () => {
    identity({});
    await ask("website");
    const before = ["before kate@example.org website", "the mail server is there"];
    expect(did.steps).toEqual(before);
    expect(did.later).toHaveLength(1);
    await all();
    expect(did.steps).toEqual([...before, "mail to kate@example.org"]);
    expect(log).not.toHaveBeenCalled();
  });

  it("that is not counted leaves when identity-svc says so, and the person sees no difference", async () => {
    for (const leaves of [204, 429]) {
      did.steps = [];
      identity({ before: 202, leaves });
      await ask("website");
      expect(did.steps).toEqual(["before kate@example.org website", "the mail server is there"]);
      await all();
      expect(did.steps.slice(2)).toEqual(["leaves kate@example.org website", ...(leaves === 204 ? ["mail to kate@example.org"] : [])]);
    }
    expect(log).not.toHaveBeenCalled();
  });

  it("of the console goes only to an administrator, and identity-svc is asked only for one", async () => {
    identity({ before: 202 });
    for (const email of ["boss@example.org", "kate@example.org"]) {
      did.steps = [];
      await ask("console", email);
      expect(did.steps).toEqual([`before ${email} console`, "the mail server is there"]);
      await all();
      expect(did.steps.slice(2)).toEqual(email === "boss@example.org" ? ["leaves boss@example.org console", "mail to boss@example.org"] : []);
    }
  });

  it("is not looked at again before the answer is given, and not made to wait for it", async () => {
    identity({ before: 202 });
    await ask("website");
    await all(0.9);
    expect(did.steps).toHaveLength(2);
    await all(0.2);
    expect(did.steps).toHaveLength(4);
  });

  it("is given back when the mail server is away, and everybody is told", async () => {
    did.verify = async () => {
      throw new Error("connect ECONNREFUSED");
    };
    identity({});
    await expect(ask("website")).rejects.toThrow("ECONNREFUSED");
    await all(0);
    expect(did.steps.at(-1)).toBe("failed kate@example.org website counted true");
    identity({ before: 202 }); // nothing is counted, so there is nothing to give back
    for (const [place, email] of [["website", "kate@example.org"], ["console", "boss@example.org"], ["console", "kate@example.org"]] as const) {
      did.steps = [];
      await expect(ask(place, email)).rejects.toThrow("ECONNREFUSED");
      await all();
      expect(did.steps).toEqual([`before ${email} ${place}`, "the mail server is there"]);
    }
  });

  // From then on `mailLink` has it.
  it("is waited for until a second after the first answer of identity-svc", async () => {
    let answer = (_: Response) => {};
    vi.stubGlobal("fetch", () => new Promise((resolve) => (answer = resolve)));
    const asked = mayMailLink("kate@example.org", "website");
    await all(3);
    expect(did.later).toHaveLength(1);
    let over = false;
    void did.later[0]!.then(() => (over = true));
    answer(new Response(null, { status: 204 }));
    await expect(asked).resolves.toBe(true);
    await all(0.9);
    expect(over).toBe(false);
    await all(0.2);
    expect(over).toBe(true);
  });

  // A pod may be told to end while the mail server is slow, and the person has gone.
  it("is waited for as soon as it is counted", async () => {
    identity({});
    did.verify = forever;
    void ask("website").catch(() => {});
    await all(1);
    expect(did.steps).toHaveLength(2);
    expect(did.later).toHaveLength(1);
    await all();
  });

  it("is given back when the mail server does not take it, and the log says why", async () => {
    did.send = async () => {
      throw new Error("452 no room for a@example.org");
    };
    for (const [place, email, before, counted] of [
      ["website", "kate@example.org", 204, true],
      ["website", "kate@example.org", 202, false],
      ["console", "boss@example.org", 202, false],
    ] as const) {
      identity({ before });
      await ask(place, email);
      await all();
      expect(did.steps.slice(-2)).toEqual([`mail to ${email}`, `failed ${email} ${place} counted ${counted}`]);
    }
    expect(said().match(/452 no room/g)).toHaveLength(3);
  });

  it("stays here when it is not in the database, and is given back", async () => {
    let ready = () => {};
    const slow = () => new Promise<void>((resolve) => (ready = resolve));
    const away = async () => {
      throw new Error("no database");
    };
    identity({});
    await expect(ask("website", "kate@example.org", away)).rejects.toThrow("no database");
    await all(2); // at once, not when the time for a mail is over
    expect(did.steps.slice(2)).toEqual(["failed kate@example.org website counted true"]);
    expect(said()).toContain("the link is not in the database");

    did.steps = [];
    const asked = ask("website", "kate@example.org", slow);
    await all(5);
    expect(did.steps).toHaveLength(2);
    ready();
    await asked;
    await all(0);
    expect(did.steps.slice(2)).toEqual(["mail to kate@example.org"]);

    did.steps = [];
    void ask("website", "kate@example.org", slow);
    await all();
    expect(did.steps.slice(2)).toEqual(["failed kate@example.org website counted true"]);
    ready();
  });

  it("is given back when nobody says whether it may leave, and stays here", async () => {
    identity({ before: 202, leaves: 503 });
    await ask("website");
    await all();
    expect(did.steps.slice(2)).toEqual(["leaves kate@example.org website"]); // identity-svc has counted nothing
    expect(said()).toContain("the answer is 503");
  });

  // A pod has 30 seconds to end, and Next.js waits for the promise of `after`.
  it("never takes longer than a pod has to end", async () => {
    identity({});
    did.verify = forever;
    let over: unknown;
    const asked = ask("website").catch((err: unknown) => (over = err));
    await all(7.9);
    expect(over).toBeUndefined();
    await all(0.2);
    expect(String(over)).toContain("not done after 8 seconds");
    expect(did.steps.at(-1)).toBe("failed kate@example.org website counted true");
    await asked;

    did.verify = async () => {};
    did.send = forever;
    await ask("website");
    let done = false;
    void did.later[0]!.then(() => (done = true));
    await all(9.9);
    expect(done).toBe(false);
    await all(0.2);
    expect(done).toBe(true);
    expect(did.steps.at(-1)).toBe("failed kate@example.org website counted true");
    expect(vi.getTimerCount()).toBe(0);
  });
});
