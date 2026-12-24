// @vitest-environment node
import { NextRequest } from "next/server";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

vi.mock("@/lib/auth", () => ({ auth: vi.fn() }));

import { POST as grant } from "@/app/api/v1/admin/credit/grants/route";
import { auth } from "@/lib/auth";

beforeEach(() => {
  vi.stubEnv("IOGRID_ADMIN_EMAILS", "first@example.org");
  vi.stubEnv("IOGRID_SERVICE_TOKEN", "service");
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({})));
  vi.mocked(auth as unknown as () => Promise<unknown>).mockResolvedValue({
    user: { id: "11111111-1111-4111-8111-111111111111", email: "first@example.org" },
  });
});
afterEach(() => {
  vi.unstubAllEnvs();
  vi.unstubAllGlobals();
});

// A form on a page of another host can send these three without being asked.
it.each(["text/plain", "application/x-www-form-urlencoded", "multipart/form-data; boundary=x", ""])(
  "a change that arrives as %j is refused",
  async (type) => {
    const headers: Record<string, string> = type ? { "content-type": type } : {};
    const request = new NextRequest("http://admin.test/api/v1/admin/credit/grants", { method: "POST", headers });
    expect((await grant(request)).status).toBe(415);
    expect(fetch).not.toHaveBeenCalled();
  },
);

it("a change that arrives as JSON goes on, with its body", async () => {
  const request = new NextRequest("http://admin.test/api/v1/admin/credit/grants", {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: '{"amount":"1"}',
  });
  expect((await grant(request)).status).toBe(200);
  const [url, init] = vi.mocked(fetch).mock.calls[0]!;
  expect(new URL(String(url)).pathname).toBe("/api/v1/admin/credit/grants");
  expect(init?.body).toBe('{"amount":"1"}');
});
