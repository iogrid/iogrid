import { describe, expect, it, vi, beforeEach, afterEach } from "vitest";

/**
 * Unit tests for `lib/bff-proxy` — the same-origin BFF proxy helper
 * that bridges NextAuth → gateway-bff for issue #237.
 *
 * We mock `@/lib/auth` so we can drive `auth()`'s return value per-
 * test; the rest is plain fetch stubbing on globalThis.
 */

vi.mock("@/lib/auth", () => ({
  auth: vi.fn(),
}));

import { auth } from "@/lib/auth";
import { GET as programLog } from "@/app/api/v1/customer/programs/[id]/logs/route";
import { POST as startProgram } from "@/app/api/v1/customer/programs/route";
import { proxyToBff } from "@/lib/bff-proxy";

type AuthFn = () => Promise<unknown>;

function setSession(user: unknown | null) {
  (auth as unknown as { mockResolvedValue: (v: unknown) => void }).mockResolvedValue(
    user ? { user } : null,
  );
}

describe("what the routes of the programs pass on besides", () => {
  it("the word for one order goes on, where the log goes on comes back, and nothing else", async () => {
    process.env.IOGRID_GATEWAY_BFF_URL = "http://upstream.test:8080";
    process.env.IOGRID_SERVICE_TOKEN = "svc-secret";
    setSession({ id: "u1" });
    const real = globalThis.fetch;
    const asked = vi.fn(async (_url: string, _init: RequestInit) => new Response("log", { headers: { "iogrid-next": "3", "x-inside": "no" } }));
    globalThis.fetch = asked as unknown as typeof fetch;
    try {
      const req = {
        url: "http://app.test/api/v1/customer/programs",
        method: "GET",
        headers: new Headers({ "idempotency-key": "once", "x-other": "no" }),
        text: async () => "",
      } as unknown as import("next/server").NextRequest;
      const log = await programLog(req);
      expect(log.headers.get("iogrid-next")).toBe("3");
      expect(log.headers.get("x-inside")).toBeNull();
      await startProgram(req);
      const sent = new Headers(asked.mock.calls[1]![1].headers);
      expect(sent.get("idempotency-key")).toBe("once");
      expect(sent.get("x-other")).toBeNull();
      await proxyToBff(req);
      expect(new Headers(asked.mock.calls[2]![1].headers).get("idempotency-key")).toBeNull();
    } finally {
      globalThis.fetch = real;
      delete process.env.IOGRID_GATEWAY_BFF_URL;
      delete process.env.IOGRID_SERVICE_TOKEN;
    }
  });
});

describe("proxyToBff (#237)", () => {
  const realFetch = globalThis.fetch;
  let lastFetchArgs: { url: string; init: RequestInit } | null = null;

  beforeEach(() => {
    lastFetchArgs = null;
    process.env.IOGRID_GATEWAY_BFF_URL = "http://upstream.test:8080";
    process.env.IOGRID_SERVICE_TOKEN = "svc-secret";
  });

  afterEach(() => {
    globalThis.fetch = realFetch;
    delete process.env.IOGRID_GATEWAY_BFF_URL;
    delete process.env.IOGRID_SERVICE_TOKEN;
    (auth as unknown as { mockReset: () => void }).mockReset();
  });

  /** Build a minimal NextRequest-shape object for unit testing. */
  function fakeReq(
    method: string,
    pathAndSearch: string,
    body?: string,
    headers: Record<string, string> = {},
  ): import("next/server").NextRequest {
    const url = `http://app.test${pathAndSearch}`;
    return {
      url,
      method,
      headers: {
        get: (k: string) =>
          headers[k.toLowerCase()] ?? headers[k] ?? null,
      },
      text: async () => body ?? "",
    } as unknown as import("next/server").NextRequest;
  }

  it("returns 401 when there is no session", async () => {
    setSession(null);
    const req = fakeReq("GET", "/api/v1/provide/earnings");
    const resp = await proxyToBff(req);
    expect(resp.status).toBe(401);
    const body = await resp.json();
    expect(body.code).toBe("unauthenticated");
  });

  it("returns 503 when IOGRID_SERVICE_TOKEN is unset (env not wired)", async () => {
    delete process.env.IOGRID_SERVICE_TOKEN;
    setSession({ id: "00000000-0000-0000-0000-000000000001" });
    const req = fakeReq("GET", "/api/v1/provide/earnings");
    const resp = await proxyToBff(req);
    expect(resp.status).toBe(503);
    const body = await resp.json();
    expect(body.code).toBe("bff_proxy_unavailable");
  });

  it("forwards GET with the service-token + X-Iogrid-User-Id headers", async () => {
    setSession({
      id: "00000000-0000-0000-0000-0000000000aa",
      email: "alice@example.com",
    });
    globalThis.fetch = (async (url: string, init: RequestInit) => {
      lastFetchArgs = { url, init };
      return new Response(JSON.stringify({ summary: { total: "12.34" } }), {
        status: 200,
        headers: { "content-type": "application/json" },
      });
    }) as typeof fetch;

    const req = fakeReq("GET", "/api/v1/provide/earnings?start=2026-01-01");
    const resp = await proxyToBff(req);
    expect(resp.status).toBe(200);
    const body = await resp.json();
    expect(body.summary.total).toBe("12.34");

    expect(lastFetchArgs).not.toBeNull();
    expect(lastFetchArgs!.url).toBe(
      "http://upstream.test:8080/api/v1/provide/earnings?start=2026-01-01",
    );
    const outHeaders = lastFetchArgs!.init.headers as Record<string, string>;
    expect(outHeaders["authorization"]).toBe("Bearer svc-secret");
    expect(outHeaders["x-iogrid-user-id"]).toBe(
      "00000000-0000-0000-0000-0000000000aa",
    );
    expect(outHeaders["x-iogrid-user-email"]).toBe("alice@example.com");
  });

  it("says when the person signed in, from the session and never from the browser", async () => {
    globalThis.fetch = (async (url: string, init: RequestInit) => {
      lastFetchArgs = { url, init };
      return new Response("{}", { status: 200 });
    }) as unknown as typeof fetch;
    const claimed = { "x-iogrid-signed-in-at": "2026-12-20T10:04:59.000Z" };
    const ask = () =>
      proxyToBff(fakeReq("POST", "/api/v1/provide/earnings/wallet/ask", "{}", claimed));
    const sent = () =>
      (lastFetchArgs!.init.headers as Record<string, string>)["x-iogrid-signed-in-at"];

    setSession({ id: "u-1", signedInAt: "2026-12-20T10:00:00.000Z" });
    await ask();
    expect(sent()).toBe("2026-12-20T10:00:00.000Z");

    setSession({ id: "u-1" });
    await ask();
    expect(sent()).toBeUndefined();
  });

  it("re-emits a 204 No Content without crashing (DELETE success path, #676)", async () => {
    // gateway-bff returns 204 on every successful DELETE (api-key revoke,
    // wallet unbind, session revoke, account/workspace delete…). The WHATWG
    // Response constructor THROWS if a 204 carries any body, even "" — which
    // previously crashed the proxy into a bare 500 ("Revoke failed" despite
    // backend success). This asserts the proxy passes the 204 through cleanly.
    setSession({ id: "00000000-0000-0000-0000-0000000000cc" });
    globalThis.fetch = (async () =>
      // upstream 204 with an empty body, like a successful DELETE.
      new Response(null, { status: 204 })) as typeof fetch;

    const req = fakeReq(
      "DELETE",
      "/api/v1/customer/api-keys/dddddddd-0000-4000-8000-00000000000d?workspace_id=eeeeeeee-0000-4000-8000-00000000000e",
    );
    const resp = await proxyToBff(req);
    expect(resp.status).toBe(204);
    expect(await resp.text()).toBe("");
  });

  it("merges session roles + extraRoles into X-Iogrid-User-Roles", async () => {
    setSession({
      id: "00000000-0000-0000-0000-0000000000bb",
      email: "ops@iogrid.org",
      roles: ["USER"],
    });
    globalThis.fetch = (async (url: string, init: RequestInit) => {
      lastFetchArgs = { url, init };
      return new Response(JSON.stringify({ rules: [] }), {
        status: 200,
        headers: { "content-type": "application/json" },
      });
    }) as typeof fetch;

    // extraRoles works for any path. We use a customer-side path
    // here to keep the test honest about what's proxied through
    // web/ — admin surfaces live in the separate admin/ app (#425).
    const req = fakeReq("GET", "/api/v1/customer/usage");
    const resp = await proxyToBff(req, { extraRoles: ["ADMIN"] });
    expect(resp.status).toBe(200);
    const outHeaders = lastFetchArgs!.init.headers as Record<string, string>;
    const roles = (outHeaders["x-iogrid-user-roles"] ?? "").split(",");
    expect(roles).toContain("USER");
    expect(roles).toContain("ADMIN");
  });

  it("forwards POST with the request body buffered", async () => {
    setSession({ id: "00000000-0000-0000-0000-0000000000cc" });
    globalThis.fetch = (async (url: string, init: RequestInit) => {
      lastFetchArgs = { url, init };
      return new Response(JSON.stringify({ accepted: true }), { status: 202 });
    }) as typeof fetch;
    const req = fakeReq(
      "POST",
      "/api/v1/provide/schedule",
      JSON.stringify({ config: { cpuCapPercent: 30 } }),
      { "content-type": "application/json" },
    );
    const resp = await proxyToBff(req);
    expect(resp.status).toBe(202);
    expect(lastFetchArgs!.init.method).toBe("POST");
    expect(lastFetchArgs!.init.body).toBe(
      JSON.stringify({ config: { cpuCapPercent: 30 } }),
    );
  });

  it("passes no-store on, so that a secret stays out of every cache", async () => {
    setSession({ id: "00000000-0000-0000-0000-0000000000cc" });
    globalThis.fetch = (async () =>
      new Response("{}", {
        status: 201,
        headers: { "cache-control": "no-store" },
      })) as typeof fetch;
    const resp = await proxyToBff(
      fakeReq("POST", "/api/v1/provide/pairing-tokens"),
    );
    expect(resp.status).toBe(201);
    expect(resp.headers.get("cache-control")).toBe("no-store");
  });

  it("returns 502 when the upstream fetch throws", async () => {
    setSession({ id: "00000000-0000-0000-0000-0000000000dd" });
    globalThis.fetch = (async () => {
      throw new Error("connect ECONNREFUSED 127.0.0.1:8080");
    }) as typeof fetch;
    const req = fakeReq("GET", "/api/v1/provide/dashboard");
    const resp = await proxyToBff(req);
    expect(resp.status).toBe(502);
    const body = await resp.json();
    expect(body.code).toBe("bff_unreachable");
  });

  // Silence "unused variable" eslint warning when only side-effects matter.
  void (auth as unknown as AuthFn);
});
