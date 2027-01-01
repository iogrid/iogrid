// @vitest-environment node
import { type NextFetchEvent, NextRequest } from "next/server";
import { encode } from "next-auth/jwt";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { authConfig } from "@/auth.config";
import middleware, { config } from "@/middleware";

const COOKIE = "authjs.session-token";
// NextAuth reads the settings when the middleware is loaded.
const SECRET = vi.hoisted(() => {
  process.env.AUTH_TRUST_HOST = "true";
  return (process.env.AUTH_SECRET = "a secret for this test only");
});

const session = (idp: string) =>
  encode({
    token: { uid: "11111111-1111-4111-8111-111111111111", email: "a@example.org", idp },
    secret: SECRET,
    salt: COOKIE,
  });

const ask = async (path: string, cookie?: string) => {
  // Next.js sets the first two. Without them NextAuth takes the address for
  // https and looks for the cookie of another name.
  const headers: Record<string, string> = {
    host: "localhost:3000",
    "x-forwarded-proto": "http",
    ...(cookie && { cookie: `${COOKIE}=${cookie}` }),
  };
  const answer = await middleware(
    new NextRequest(`http://localhost:3000${path}`, { headers }),
    {} as NextFetchEvent,
  );
  return {
    passes: answer?.headers.get("x-middleware-next") === "1",
    leadsTo: answer?.headers.get("location"),
    cookies: answer?.headers.getSetCookie(),
  };
};

describe("the middleware", () => {
  // Such an answer may arrive after the one to a sign-out.
  it.each(["/home", "/account", "/balance/earned"])(
    "lets a signed-in person see %s and gives no new session",
    async (path) => {
      expect(await ask(path, await session("identity-svc"))).toEqual({
        passes: true,
        leadsTo: null,
        cookies: [],
      });
    },
  );

  it.each([
    ["no session", async () => undefined],
    ["a session of another kind", () => session("website")],
    ["a cookie that is no session", async () => "x"],
  ])("sends a person with %s to the sign-in", async (_name, cookie) => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    expect(await ask("/home", await cookie())).toEqual({
      passes: false,
      leadsTo: "http://localhost:3000/in?to=%2Fhome",
      cookies: [],
    });
  });
});

describe("the middleware of a closed website", () => {
  beforeEach(() => vi.stubEnv("IOGRID_PRIVATE_BETA", "true"));
  afterEach(() => vi.unstubAllEnvs());

  it.each(["/home", "/macs", "/macs/new/get", "/macs/x", "/phones", "/balance/earned", "/builds", "/you", "/use/vpn", "/show", `/show/${"a".repeat(32)}`, `/phone/${"a".repeat(32)}`])(
    "sends a person without a session from %s to the door, and keeps the way back",
    async (path) => {
      expect((await ask(`${path}?a=1`)).leadsTo).toBe(
        `http://localhost:3000/in?to=${encodeURIComponent(`${path}?a=1`)}`,
      );
    },
  );

  it.each(["/phone", "/macs/new", "/macs/new/mac", "/macs/new/gets", "/macs/new/small"])("shows %s to everybody", async (path) => {
    expect((await ask(path)).passes).toBe(true);
  });

  it.each(["/account", "/account?error=Verification"])("leaves it to %s to say what went wrong", async (path) => {
    expect((await ask(path)).passes).toBe(true);
  });

  it("lets a person with a session go on, for the page to ask whether she is still invited", async () => {
    expect((await ask("/home", await session("identity-svc"))).passes).toBe(true);
  });

  it.each([["", false], ["false", false], ["true", true], ["1", true], ["True", true]])(
    "is closed or open by the setting: %j",
    async (value, closed) => {
      vi.stubEnv("IOGRID_PRIVATE_BETA", value);
      expect((await ask("/home")).leadsTo).toContain("/in?to=");
      // Open, such a page asks by itself.
      expect((await ask("/account/sign-in-keys")).passes).toBe(!closed);
    },
  );
});

describe("the way back from a payment", () => {
  const BACK = "/balance?workspace=w&topup=0f0f0f0f-0000-4000-8000-000000000001";
  afterEach(() => vi.unstubAllEnvs());

  it.each(["true", "false"])("leads to the page about the payment without a session (closed: %s)", async (closed) => {
    vi.stubEnv("IOGRID_PRIVATE_BETA", closed);
    expect((await ask(BACK)).leadsTo).toBe(`http://localhost:3000/payment?callbackUrl=${encodeURIComponent(BACK)}`);
    expect((await ask(BACK, await session("identity-svc"))).passes).toBe(true);
    expect((await ask("/balance?workspace=w")).leadsTo).toContain("/in?to=");
  });
});

describe("the page of a demo", () => {
  const get = () =>
    middleware(
      new NextRequest("http://localhost:3000/demo", { headers: { "x-nonce": "mine", host: "localhost:3000" } }),
      {} as NextFetchEvent,
    );

  it("speaks to build-gateway only, and runs only our scripts", async () => {
    vi.stubEnv("IOGRID_BUILD_URL", "https://build.example/");
    const [a, b] = [await get(), await get()];
    vi.unstubAllEnvs();
    const policy = a!.headers.get("content-security-policy")!;
    const nonce = /'nonce-([^']{24})'/.exec(policy)![1]!;
    expect(policy.replaceAll(nonce, "N").split("; ")).toEqual([
      "default-src 'none'",
      "script-src 'self' 'nonce-N' 'strict-dynamic'",
      "style-src 'self' 'nonce-N'",
      "img-src 'self'",
      "font-src 'self'",
      "manifest-src 'self'",
      "connect-src https://build.example wss://build.example",
      "base-uri 'none'",
      "form-action 'none'",
      "frame-ancestors 'none'",
    ]);
    expect(b!.headers.get("content-security-policy")).not.toContain(nonce);
    expect(a!.headers.get("referrer-policy")).toBe("no-referrer");
    // What the layout and Next.js get, whatever the browser has sent.
    expect(a!.headers.get("x-middleware-request-x-nonce")).toBe(nonce);
    expect(a!.headers.get("x-middleware-request-content-security-policy")).toBe(policy);
  });
});

describe("the page of a customer's phone", () => {
  const PHONE = `/phone/${"a".repeat(32)}?workspace=11111111-1111-4111-8111-111111111111`;
  const get = async (cookie: string) =>
    (await middleware(
      new NextRequest(`http://localhost:3000${PHONE}`, {
        headers: { host: "localhost:3000", "x-forwarded-proto": "http", cookie: `${COOKIE}=${cookie}` },
      }),
      {} as NextFetchEvent,
    ))!;

  it("is for whoever is signed in only, and he comes back to it", async () => {
    expect(await ask(PHONE)).toEqual({
      passes: false,
      leadsTo: `http://localhost:3000/in?to=${encodeURIComponent(PHONE)}`,
      cookies: [],
    });
  });

  it("has the policy of a demo, and asks this website too", async () => {
    vi.stubEnv("IOGRID_BUILD_URL", "https://build.example/");
    const { headers } = await get(await session("identity-svc"));
    vi.unstubAllEnvs();
    const policy = headers.get("content-security-policy")!.split("; ");
    expect(policy).toContain("default-src 'none'");
    expect(policy).toContain("connect-src 'self' https://build.example wss://build.example");
    expect(policy).toContain("frame-ancestors 'none'");
    expect(headers.get("x-middleware-request-x-nonce")).toHaveLength(24);
    expect(headers.getSetCookie()).toEqual([]);
    // With it the page with all phones could not find this window again.
    expect(headers.get("cross-origin-opener-policy")).toBeNull();
  });
});

describe("the page that connects a Mac", () => {
  // The browser alone knows what stands behind the "#", and a way over the sign-in loses it.
  it.each(["true", "false"])("stays where it is without a session (closed: %s)", async (closed) => {
    vi.stubEnv("IOGRID_PRIVATE_BETA", closed);
    const answer = (await middleware(
      new NextRequest("http://localhost:3000/connect", { headers: { host: "localhost:3000" } }),
      {} as NextFetchEvent,
    ))!;
    vi.unstubAllEnvs();
    expect([answer.status, answer.headers.get("location")]).toEqual([200, null]);
    const policy = answer.headers.get("content-security-policy")!;
    expect(policy).toContain("default-src 'none'");
    expect(policy).toContain("connect-src 'self' ");
    expect(answer.headers.get("referrer-policy")).toBe("no-referrer");
    expect(config.matcher).toContain("/connect");
  });
});

describe("the page that connects a program", () => {
  it("is for whoever is signed in, and the way there keeps the code", async () => {
    expect((await ask("/connect/app?code=BCDF-GHJK")).leadsTo).toBe("http://localhost:3000/in?to=%2Fconnect%2Fapp%3Fcode%3DBCDF-GHJK");
    expect(config.matcher).toContain("/connect/app");
  });

  it("stands in no frame, and speaks only to us", async () => {
    const answer = (await middleware(
      new NextRequest("http://localhost:3000/connect/app", {
        headers: { host: "localhost:3000", "x-forwarded-proto": "http", cookie: `${COOKIE}=${await session("identity-svc")}` },
      }),
      {} as NextFetchEvent,
    ))!;
    const policy = answer.headers.get("content-security-policy")!.split("; ");
    expect(policy).toContain("default-src 'none'");
    expect(policy).toContain("frame-ancestors 'none'");
    expect(policy.find((p) => p.startsWith("connect-src"))).toContain("'self'");
    expect(answer.headers.get("referrer-policy")).toBe("no-referrer");
  });
});

describe("the page with the code of a month of the VPN", () => {
  const get = async (path: string, cookie = "") =>
    (await middleware(
      new NextRequest(`http://localhost:3000${path}`, {
        headers: { host: "localhost:3000", "x-forwarded-proto": "http", ...(cookie && { cookie: `${COOKIE}=${cookie}` }) },
      }),
      {} as NextFetchEvent,
    ))!;

  it("runs only our scripts, and asks nobody but this website", async () => {
    const { headers } = await get("/balance/vpn", await session("identity-svc"));
    const nonce = headers.get("x-middleware-request-x-nonce")!;
    expect(nonce).toHaveLength(24);
    const policy = headers.get("content-security-policy")!.split("; ");
    for (const rule of ["default-src 'none'", `script-src 'self' 'nonce-${nonce}' 'strict-dynamic'`, "connect-src 'self'", "frame-ancestors 'none'"])
      expect(policy).toContain(rule);
    expect(headers.get("referrer-policy")).toBe("no-referrer");
  });

  it("is for whoever is signed in only, and the pages beside it stay as they are", async () => {
    expect((await get("/balance/vpn")).headers.get("location")).toBe("http://localhost:3000/in?to=%2Fbalance%2Fvpn");
    expect((await get("/balance/buy", await session("identity-svc"))).headers.get("content-security-policy")).toBeNull();
  });
});

describe("the page of an install link", () => {
  const get = async (path: string) =>
    (await middleware(
      new NextRequest(`http://localhost:3000${path}`, { headers: { host: "localhost:3000" } }),
      {} as NextFetchEvent,
    ))!;

  // What stands below /install/ by mistake can have a piece of a link in its address.
  it.each(["/install/b", "/install/i", "/install/b/x"])("%s has the policy of a demo without its socket", async (path) => {
    vi.stubEnv("IOGRID_BUILD_URL", "https://build.example/");
    const { headers } = await get(path);
    vi.unstubAllEnvs();
    const policy = headers.get("content-security-policy")!.split("; ");
    expect(policy).toContain("default-src 'none'");
    expect(policy).toContain("connect-src https://build.example");
    expect(policy).toContain("frame-ancestors 'none'");
    expect(headers.get("referrer-policy")).toBe("no-referrer");
    expect(headers.get("x-middleware-request-x-nonce")).toHaveLength(24);
  });

  it("is open while the rest of the website is closed", async () => {
    vi.stubEnv("IOGRID_PRIVATE_BETA", "true");
    const [link, closed] = [await get("/install/b"), await get("/home")];
    vi.unstubAllEnvs();
    expect([link.status, link.headers.get("location")]).toEqual([200, null]);
    expect(closed.headers.get("location")).toBe("http://localhost:3000/in?to=%2Fhome");
  });

  it("is one that Next.js brings here", () => {
    expect(config.matcher).toContain("/install/:path+");
  });
});

it("a session says when it really ends", async () => {
  const end = "2030-01-02T03:04:05.000Z";
  const shown = await authConfig.callbacks.session({
    session: { user: {}, expires: "2031-01-01T00:00:00.000Z" },
    token: { uid: "1", exp: Date.parse(end) / 1000 },
  } as unknown as Parameters<typeof authConfig.callbacks.session>[0]);
  expect(shown.expires).toBe(end);
});
