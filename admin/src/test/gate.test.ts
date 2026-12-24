// @vitest-environment node
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { NextRequest } from "next/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("@/lib/auth", () => ({ auth: vi.fn() }));
const mail = vi.hoisted(() => ({
  verify: vi.fn(async () => true),
  sendMail: vi.fn(async (_: { to: string }) => ({ rejected: [], pending: [] })),
  later: [] as (() => Promise<void>)[],
}));
vi.mock("nodemailer", () => ({ createTransport: () => mail }));
// The mail of NextAuth itself; scripts/test-web-from-files.mjs has the real one.
vi.mock("next-auth/providers/nodemailer", () => ({
  default: () => ({
    sendVerificationRequest: ({ identifier }: { identifier: string }) => mail.sendMail({ to: identifier }),
  }),
}));
vi.mock("next/headers", () => ({ headers: async () => new Headers() }));
vi.mock("next/server", async (original) => ({
  ...(await original<object>()),
  after: (task: () => Promise<void>) => mail.later.push(task),
}));

import { GET as abuseQueue } from "@/app/api/v1/admin/abuse-queue/route";
import { POST as listProviders } from "@/app/api/v1/providers/list/route";
import { authConfig } from "@/auth.config";
import { isAdminEmail } from "@/lib/admin-emails";
import { mailAdministrator } from "@/lib/admin-mail";
import { auth } from "@/lib/auth";
import { authLogger } from "@/lib/auth-logger";

const signedIn = (email: string) =>
  vi.mocked(auth as unknown as () => Promise<unknown>).mockResolvedValue({
    user: { id: "11111111-1111-4111-8111-111111111111", email },
  });

beforeEach(() => {
  vi.stubEnv("IOGRID_ADMIN_EMAILS", "First@example.org, second@example.org");
  vi.stubEnv("IOGRID_SERVICE_TOKEN", "service");
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => Response.json({})),
  );
});
afterEach(() => {
  vi.unstubAllEnvs();
  vi.unstubAllGlobals();
});

describe("the list of administrators", () => {
  it("does not regard capital letters", () => {
    expect(isAdminEmail("first@example.org")).toBe(true);
    expect(isAdminEmail("SECOND@example.org")).toBe(true);
  });

  it("lets nobody else in, and nobody at all when it is empty", () => {
    expect(isAdminEmail("third@example.org")).toBe(false);
    expect(isAdminEmail(undefined)).toBe(false);
    vi.stubEnv("IOGRID_ADMIN_EMAILS", "");
    expect(isAdminEmail("")).toBe(false);
    expect(isAdminEmail("first@example.org")).toBe(false);
  });
});

describe("a sign-in link", () => {
  const ask = (identifier: string) =>
    mailAdministrator({
      identifier,
      url: "http://localhost/api/auth/callback/nodemailer?token=secret",
      provider: { server: { host: "mail" }, from: "no-reply@example.org" },
      theme: {},
    } as never);
  beforeEach(() => {
    mail.verify.mockClear();
    mail.sendMail.mockClear();
    mail.later.length = 0;
  });

  it("goes only to an address on the list, and nobody can see the difference", async () => {
    await expect(ask("third@example.org")).resolves.toBeUndefined();
    expect(mail.verify).toHaveBeenCalledTimes(1);
    expect(mail.later).toHaveLength(0);
    await expect(ask("first@example.org")).resolves.toBeUndefined();
    expect(mail.verify).toHaveBeenCalledTimes(2);
    expect(mail.sendMail).not.toHaveBeenCalled(); // the answer does not wait for it
    await Promise.all(mail.later.map((task) => task()));
    expect(mail.sendMail.mock.calls.map(([m]) => m.to)).toEqual(["first@example.org"]);
  });

  it("tells everybody when the mail server is away, and counts for nobody", async () => {
    const dir = mkdtempSync(path.join(tmpdir(), "workload-"));
    writeFileSync(path.join(dir, "identity-svc"), "s3cr3t.i.d");
    vi.stubEnv("IOGRID_WORKLOAD_DIR", dir);
    mail.verify.mockRejectedValue(new Error("connect ECONNREFUSED"));
    const fetcher = vi.fn(async (_url: string, _init: RequestInit) => new Response(null, { status: 204 }));
    vi.stubGlobal("fetch", fetcher);
    for (const email of ["first@example.org", "third@example.org"]) {
      await expect(ask(email)).rejects.toThrow("ECONNREFUSED");
      const [url, init] = fetcher.mock.lastCall!;
      expect(url).toMatch(/\/internal\/v1\/sign-in-mails\/failed$/);
      expect(JSON.parse(init.body as string)).toEqual({ email, console: true, left: false });
      expect(init.headers).toMatchObject({ "x-iogrid-workload": "s3cr3t.i.d" });
      expect(init.redirect).toBe("error");
    }
    rmSync(dir, { recursive: true });
    mail.verify.mockResolvedValue(true);
  });

  it("that the mail server refuses is in the log, and stays counted", async () => {
    const log = vi.spyOn(console, "error").mockImplementation(() => {});
    mail.sendMail.mockRejectedValueOnce(new Error("452 no room for first@example.org"));
    await ask("first@example.org");
    await Promise.all(mail.later.map((task) => task()));
    const said = log.mock.calls.flat().join(" ");
    // Only somebody on the list could get a count back, and who asks would see it.
    expect(fetch).not.toHaveBeenCalled();
    expect(said).toContain("452 no room");
    expect(said).not.toContain("first@example.org");
    expect(said).not.toContain("secret");
    log.mockRestore();
  });
});

describe("the address that the list is asked about", () => {
  // In the table, with the name of whoever had the address first.
  const user = { id: "1", email: "first@example.org", name: "First" };

  it.each([
    ["organization", "Third@example.org", "third@example.org", null],
    ["google", "Third@example.org", "third@example.org", null],
    ["nodemailer", undefined, "first@example.org", "First"],
  ])("is the one that this sign-in has proven: %s", async (provider, email, want, name) => {
    const token = { email: user.email, name: user.name };
    const account = { provider };
    const profile = email ? { email } : undefined;
    const now = await authConfig.callbacks.jwt({ token, user, account, profile } as never);
    expect(now).toMatchObject({ uid: "1", email: want, name });
    expect(await authConfig.callbacks.jwt({ token: now } as never)).toEqual(now);
  });
});

describe("a sign-in with Google", () => {
  const says = (profile: object, provider = "google") =>
    authConfig.callbacks.signIn({ account: { provider }, profile: { email_verified: true, ...profile } });

  it("counts for a mailbox that Google runs", () => {
    expect(says({ email: "First@Gmail.com" })).toBe(true);
    expect(says({ email: "first@example.org", hd: "example.org" })).toBe(true);
    expect(says({ email: "first@gmail.com", email_verified: false })).toBe(false);
  });

  it("does not count for another one, which may have a new owner", () => {
    expect(says({ email: "first@example.org" })).toBe(false);
    expect(says({ email: "first@notgmail.com" })).toBe(false);
    expect(says({})).toBe(false);
  });

  it("is a rule for Google alone", () => {
    expect(says({ email: "first@example.org" }, "organization")).toBe(true);
    expect(authConfig.callbacks.signIn({ account: { provider: "nodemailer" } })).toBe(true);
  });
});

it("the log of NextAuth is the one without claims and tokens", () => {
  expect(authConfig.logger).toBe(authLogger);
});

// Both add the ADMIN role to a request, so both look at the list themselves:
// a request that gets around the middleware must not get that role.
describe.each([
  ["the bridge to gateway-bff", abuseQueue, "GET", "/api/v1/admin/abuse-queue"],
  ["the list of providers", listProviders, "POST", "/api/v1/providers/list"],
] as const)("%s", (_name, handler, method, path) => {
  const request = () => new NextRequest(`http://admin.test${path}`, { method });

  it("refuses a person who is not on the list", async () => {
    signedIn("third@example.org");
    expect((await handler(request())).status).toBe(403);
    expect(fetch).not.toHaveBeenCalled();
  });

  it("asks as an administrator for one who is", async () => {
    signedIn("first@example.org");
    expect((await handler(request())).status).toBe(200);
    const [url, init] = vi.mocked(fetch).mock.calls[0]!;
    if (method === "GET") expect(new URL(String(url)).pathname).toBe(path);
    expect(init?.headers).toMatchObject({ "x-iogrid-user-roles": "ADMIN" });
  });
});
