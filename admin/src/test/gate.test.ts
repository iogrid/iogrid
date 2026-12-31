// @vitest-environment node
import { NextRequest } from "next/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("@/lib/auth", () => ({ auth: vi.fn() }));

import { GET as abuseQueue } from "@/app/api/v1/admin/abuse-queue/route";
import { POST as invite } from "@/app/api/v1/admin/wishes/invite/route";
import { POST as listProviders } from "@/app/api/v1/admin/providers/list/route";
import { authConfig } from "@/auth.config";
import { isAdminEmail } from "@/lib/admin-emails";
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
  ["the list of providers", listProviders, "POST", "/api/v1/admin/providers/list"],
] as const)("%s", (_name, handler, method, path) => {
  const request = () =>
    new NextRequest(`http://admin.test${path}`, {
      method,
      ...(method === "POST" && { headers: { "content-type": "application/json", origin: "http://admin.test" }, body: "{}" }),
    });

  it("refuses a person who is not on the list", async () => {
    signedIn("third@example.org");
    expect((await handler(request())).status).toBe(403);
    expect(fetch).not.toHaveBeenCalled();
  });

  it("asks as an administrator for one who is", async () => {
    signedIn("first@example.org");
    expect((await handler(request())).status).toBe(200);
    const [url, init] = vi.mocked(fetch).mock.calls[0]!;
    expect(new URL(String(url)).pathname).toBe(path);
    expect(init?.headers).toMatchObject({ "x-iogrid-user-roles": "ADMIN" });
  });
});

it("an answer without a body arrives as one: a service says 204 when it has done what was asked", async () => {
  signedIn("first@example.org");
  vi.mocked(fetch).mockImplementation(async () => new Response(null, { status: 204 }));
  const asks = (path: string) =>
    new NextRequest(`http://localhost${path}`, {
      method: "POST",
      headers: { "content-type": "application/json", origin: "http://localhost" },
      body: JSON.stringify({ mail: "person@example.com" }),
    });
  const answer = await invite(asks("/api/v1/admin/wishes/invite"));
  expect([answer.status, answer.body]).toEqual([204, null]);
  expect((await listProviders(asks("/api/v1/admin/providers/list"))).status).toBe(204);
});
