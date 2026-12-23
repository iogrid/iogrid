// @vitest-environment node
import { NextRequest } from "next/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("@/lib/auth", () => ({ auth: vi.fn() }));

import { GET as abuseQueue } from "@/app/api/v1/admin/abuse-queue/route";
import { POST as listProviders } from "@/app/api/v1/providers/list/route";
import { isAdminEmail } from "@/lib/admin-emails";
import { auth } from "@/lib/auth";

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
