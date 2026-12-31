// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { codeMessage } from "@/lib/code-message";
import { authLogger } from "@/lib/auth-logger";
import { askForCode, asked, digits, forgetCode, ledToFault, noteUninvited, redeemCode } from "@/lib/sign-in-code";

const jar = vi.hoisted(() => ({
  set: [] as { name: string; value: string; options: Record<string, unknown> }[],
  has: new Map<string, string>(),
  headers: new Headers(),
}));
vi.mock("next/headers", () => ({
  headers: async () => jar.headers,
  cookies: async () => ({
    get: (name: string) => (jar.has.has(name) ? { value: jar.has.get(name) } : undefined),
    set: (name: string, value: string, options: { maxAge: number }) => {
      jar.set.push({ name, value, options });
      if (options.maxAge > 0) jar.has.set(name, value);
      else jar.has.delete(name);
    },
  }),
}));
// What it says about an error is in link-mail.test.ts.
vi.mock("@/lib/auth-logger", () => ({ authLogger: { error: vi.fn() } }));

const ANN = "ann@example.org";
const NAME = "__Host-iogrid-admin-code";

/** identity-svc answers with these, one after the other. */
function identity(...statuses: (number | Error)[]) {
  const calls: { url: string; init: RequestInit; body: Record<string, unknown> }[] = [];
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    calls.push({ url, init, body: init.body ? JSON.parse(init.body as string) : {} });
    const next = statuses[Math.min(calls.length, statuses.length) - 1]!;
    if (next instanceof Error) throw next;
    return new Response(null, { status: next });
  });
  return calls;
}

beforeEach(() => {
  jar.set.length = 0;
  jar.has.clear();
  jar.headers = new Headers({ "x-forwarded-for": "203.0.113.7" });
  vi.stubEnv("AUTH_URL", "https://grid.example");
  vi.stubEnv("IOGRID_IDENTITY_SVC_URL", "http://identity");
  vi.stubEnv("IOGRID_SERVICE_TOKEN", "service");
  vi.stubEnv("DATABASE_URL", "postgres://db/web");
  vi.useFakeTimers({ toFake: ["Date"] });
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllEnvs();
  vi.unstubAllGlobals();
});

it("reads six digits however they are typed", () => {
  for (const typed of ["123456", " 123 456\n", "123-456", "123\u00a0456", "123\u2013456", "1 2 3 4 5 6", "１２３４５６", "\u200b123456"]) {
    expect(digits(typed), JSON.stringify(typed)).toBe("123456");
  }
  for (const typed of ["", "12345", "1234567", "12345a", "123.456", "+123456", "١٢٣٤٥٦"]) {
    expect(digits(typed), JSON.stringify(typed)).toBeUndefined();
  }
});

describe("asking for a code", () => {
  it("tells identity-svc the address, the browser and where the person is, and remembers it in a cookie", async () => {
    const calls = identity(202);
    await expect(askForCode(" Ann@Example.org ")).resolves.toBeUndefined();
    const [{ url, init, body }] = calls as [(typeof calls)[0]];
    expect(url).toBe("http://identity/internal/v1/sign-in-codes");
    expect(init).toMatchObject({ method: "POST", redirect: "error" });
    expect(init.headers).toMatchObject({ authorization: "Bearer service", "x-forwarded-for": "203.0.113.7" });
    expect(body.email).toBe(ANN);
    expect(body.browser).toMatch(/^[\w-]{43}$/);
    expect(jar.set).toHaveLength(1);
    expect(jar.set[0]).toMatchObject({
      name: NAME,
      options: { httpOnly: true, secure: true, sameSite: "lax", path: "/", maxAge: 600 },
    });
    expect(await asked()).toEqual({ email: ANN, browser: body.browser, at: Date.now() });
  });

  it("has another cookie without https", async () => {
    vi.stubEnv("AUTH_URL", "http://localhost:3000");
    identity(202);
    await askForCode(ANN);
    expect(jar.set[0]).toMatchObject({ name: "iogrid-admin-code", options: { secure: false } });
  });

  it("keeps the secret for the next code, and takes a new one in another browser", async () => {
    const calls = identity(202);
    await askForCode(ANN);
    await askForCode(ANN);
    await askForCode("bob@example.org");
    jar.has.clear();
    await askForCode(ANN);
    const [first, second, third, fourth] = calls.map((c) => c.body.browser);
    expect([second, third]).toEqual([first, first]);
    expect(fourth).not.toBe(first);
  });

  it("remembers nothing when no code was asked for, and says why", async () => {
    for (const [status, problem] of [
      [429, "many"],
      [400, "address"],
      [503, "away"],
      [500, "away"],
      [401, "away"],
      [404, "away"],
      [new Error("no answer"), "away"],
    ] as const) {
      identity(status);
      expect(await askForCode(ANN), String(status)).toBe(problem);
    }
    const calls = identity(202);
    for (const typed of ["", "ann", `${ANN},bob@example.org`]) expect(await askForCode(typed)).toBe("address");
    expect(calls).toHaveLength(0);
    expect(jar.set).toHaveLength(0);
  });
});

it("says in the log, and to nobody else, that an administrator is not invited", async () => {
  vi.stubEnv("IOGRID_ADMIN_EMAILS", ANN);
  const calls = identity(204, 403, 503);
  for (const said of [0, 1, 0]) {
    vi.mocked(authLogger.error).mockClear();
    await noteUninvited(" Ann@Example.org ");
    expect(authLogger.error).toHaveBeenCalledTimes(said);
  }
  expect(calls[0]).toMatchObject({ url: "http://identity/internal/v1/invited", body: { email: ANN } });
  await noteUninvited("bob@example.org");
  await noteUninvited("ann");
  expect(calls).toHaveLength(3);
});

describe("using a code", () => {
  it("goes with the address and the secret of the cookie, never with something from the form", async () => {
    const calls = identity(202, 204);
    await askForCode(ANN);
    await expect(redeemCode("123 456")).resolves.toEqual({ email: ANN });
    expect(calls[1]!.url).toBe("http://identity/internal/v1/sign-in-codes/use");
    expect(calls[1]!.body).toEqual({ email: ANN, browser: calls[0]!.body.browser, code: "123456" });
  });

  it("asks nobody without a cookie, or for what cannot be a code", async () => {
    const calls = identity(202, 204);
    await expect(redeemCode("123456")).resolves.toEqual({ problem: "old" });
    await askForCode(ANN);
    await expect(redeemCode("12345")).resolves.toEqual({ problem: "digits" });
    expect(calls).toHaveLength(1);
  });

  it("proves nothing but with the one good answer", async () => {
    for (const [status, problem] of [
      [403, "wrong"],
      [410, "old"],
      [429, "tries"],
      [200, "away"],
      [202, "away"],
      [404, "away"],
      [401, "away"],
      [500, "away"],
      [new Error("no answer"), "away"],
    ] as const) {
      identity(202, status);
      await askForCode(ANN);
      expect(await redeemCode("123456"), String(status)).toEqual({ problem });
    }
  });

  it("forgets it after ten minutes, and for another address", async () => {
    identity(202);
    await askForCode(ANN);
    vi.setSystemTime(Date.now() + 9 * 60_000);
    expect(await asked()).toBeDefined();
    vi.setSystemTime(Date.now() + 60_000);
    expect(await asked()).toBeUndefined();
    await askForCode(ANN);
    await forgetCode();
    expect(await asked()).toBeUndefined();
    expect(jar.set.at(-1)).toMatchObject({ name: NAME, value: "", options: { maxAge: 0, secure: true, path: "/" } });
  });

  it("takes no cookie that is not ours", async () => {
    const good = { email: ANN, browser: "x".repeat(43), at: Date.now() };
    const has = (value: unknown) => jar.has.set(NAME, Buffer.from(JSON.stringify(value)).toString("base64url"));
    has(good);
    expect(await asked()).toEqual(good);
    for (const odd of [
      { ...good, browser: "short" },
      { ...good, browser: undefined },
      { ...good, email: `${ANN},bob@example.org` },
      { ...good, email: undefined },
      { ...good, at: "now" },
      { ...good, at: Date.now() + 60_000 },
      null,
      "text",
    ]) {
      has(odd);
      expect(await asked(), JSON.stringify(odd)).toBeUndefined();
    }
    jar.has.set(NAME, "{");
    expect(await asked()).toBeUndefined();
  });
});

describe("a browser that has signed in before", () => {
  const KNOWN = NAME.replace("code", "known");
  const signsIn = async (email = ANN) => {
    identity(202, 204);
    await askForCode(email);
    await redeemCode("123456");
    await forgetCode();
  };
  /** What identity-svc hears about the browser with the next question. */
  const says = async (email = ANN) => {
    const calls = identity(202);
    await askForCode(email);
    return calls[0]!.body.known;
  };
  beforeEach(() => vi.stubEnv("AUTH_SECRET", "ours"));

  it("asks on its own count, for this address and for half a year", async () => {
    expect(await says()).toBe(false);
    await signsIn();
    const kept = jar.set.find((c) => c.name === KNOWN)!;
    expect(kept.options).toMatchObject({ httpOnly: true, secure: true, sameSite: "lax", path: "/", maxAge: 180 * 86_400 });
    expect(kept.value).not.toContain("ann");
    expect(await says()).toBe(true);
    expect(await says("bob@example.org")).toBe(false);
    vi.setSystemTime(Date.now() + 180 * 86_400_000);
    expect(await says()).toBe(false);
  });

  it("is not known for a wrong code, or with a cookie that we have not sealed", async () => {
    identity(202, 403);
    await askForCode(ANN);
    await redeemCode("123456");
    expect(jar.has.has(KNOWN)).toBe(false);
    await signsIn();
    const [until, its] = jar.has.get(KNOWN)!.split(".") as [string, string];
    for (const odd of ["", "x", until, `${until}.`, `${Number(until) + 1}.${its}`, `${until}.${"x".repeat(its.length)}`, `${until}.${its}x`]) {
      jar.has.set(KNOWN, odd);
      expect(await says(), odd).toBe(false);
    }
    jar.has.set(KNOWN, `${until}.${its}`);
    expect(await says()).toBe(true);
    vi.stubEnv("AUTH_SECRET", "another");
    expect(await says()).toBe(false);
  });

  it("is a new one each time where we have no secret", async () => {
    vi.stubEnv("AUTH_SECRET", "");
    vi.stubEnv("NEXTAUTH_SECRET", "");
    await signsIn();
    expect(jar.has.has(KNOWN)).toBe(false);
    expect(await says()).toBe(false);
  });
});

describe("whether there are codes", () => {
  const fresh = async () => {
    vi.resetModules();
    return (await import("@/lib/sign-in-code")).signsInByCode;
  };

  it("says what identity-svc says, for a minute", async () => {
    const calls = identity(204, 404);
    const signsInByCode = await fresh();
    expect([await signsInByCode(), await signsInByCode()]).toEqual([true, true]);
    expect(calls).toHaveLength(1);
    expect(calls[0]!.init.method).toBe("GET");
    vi.setSystemTime(Date.now() + 60_000);
    expect(await signsInByCode()).toBe(false);
  });

  it("keeps the last answer when there is none, and begins with no", async () => {
    identity(new Error("no answer"), 204, 503, new Error("no answer"), 404);
    const signsInByCode = await fresh();
    const said = [];
    for (let i = 0; i < 5; i++) {
      said.push(await signsInByCode());
      vi.setSystemTime(Date.now() + 60_000);
    }
    expect(said).toEqual([false, true, true, true, false]);
  });

  it("is no without a database: there would be no person to sign in", async () => {
    vi.stubEnv("DATABASE_URL", "");
    const calls = identity(204);
    expect(await (await fresh())()).toBe(false);
    expect(calls).toHaveLength(0);
  });
});

it.each([
  ["https://iogrid.org/api/auth/callback/code?", true],
  ["/api/auth/callback/code", true],
  ["https://iogrid.org/account?error=Configuration", true],
  ["https://iogrid.org/home", false],
  ["/home?error=x", false],
  ["https://iogrid.org/balance?a=1&error=x", false],
  ["/account?callbackUrl=%2Fhome", false],
])("knows where NextAuth leads after a fault of its settings: %s", (to, fault) => {
  expect(ledToFault(to)).toBe(fault);
});

it("has its own sentence for each problem, and one for whatever else the address of the page says", () => {
  const all = (["address", "digits", "many", "away", "wrong", "old", "tries", "stranger", "fault"] as const).map((problem) => codeMessage(problem));
  expect(new Set(all).size).toBe(all.length);
  expect(codeMessage(undefined)).toBeUndefined();
  for (const odd of ["", "toString", "__proto__", "<b>"]) expect(codeMessage(odd)).toBe(codeMessage("fault"));
});
