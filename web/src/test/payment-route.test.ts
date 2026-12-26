import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { GET } from "@/app/api/v1/payments/[id]/route";

const ORDER = "0c6b1a52-3f0e-4c38-9a3e-5d6f7a8b9c0d";
const WORKSPACE = "7b1f0c9e-2d4a-4f6b-8c1d-0e2f3a4b5c6d";

const ask = (id = ORDER, workspace = WORKSPACE, headers: Record<string, string> = {}) =>
  GET(new Request(`https://grid.example/api/v1/payments/${id}?workspace_id=${workspace}`, { headers }), {
    params: Promise.resolve({ id }),
  });

describe("what became of an order, for a buyer who is not signed in", () => {
  const upstream = vi.fn<typeof fetch>();

  beforeEach(() => {
    vi.stubEnv("IOGRID_GATEWAY_BFF_URL", "http://bff.test:8080/");
    vi.stubEnv("IOGRID_SERVICE_TOKEN", "ours");
    vi.stubGlobal("fetch", upstream);
  });
  afterEach(() => {
    upstream.mockReset();
    vi.unstubAllEnvs();
    vi.unstubAllGlobals();
  });

  it("hands on the question with the place it comes from, and without a token of ours", async () => {
    upstream.mockResolvedValue(new Response('{"state":"added","amount":"50"}'));
    const answer = await ask(ORDER, WORKSPACE, { "x-forwarded-for": "203.0.113.7", cookie: "session=1" });
    expect(await answer.json()).toEqual({ state: "added", amount: "50" });
    expect(answer.headers.get("cache-control")).toBe("no-store");
    const [url, init] = upstream.mock.calls[0]!;
    expect(url).toBe(`http://bff.test:8080/api/v1/payments/${ORDER}?workspace_id=${WORKSPACE}`);
    expect(init).toMatchObject({ cache: "no-store", redirect: "error" });
    expect(init!.headers).toEqual({ "x-forwarded-for": "203.0.113.7" });
  });

  it("asks nothing about an id that is none", async () => {
    for (const [id, workspace] of [["1", WORKSPACE], [ORDER, ""], [`${ORDER}/x`, WORKSPACE], [ORDER, "../balance"]] as const) {
      expect((await ask(id, workspace)).status).toBe(400);
    }
    expect(upstream).not.toHaveBeenCalled();
  });

  it("says that the order is unknown, that there were too many questions, or that nobody answers", async () => {
    for (const status of [404, 429]) {
      upstream.mockResolvedValueOnce(new Response("{}", { status }));
      expect((await ask()).status).toBe(status);
    }
    upstream.mockRejectedValueOnce(new Error(`no way to ${ORDER}`));
    const answer = await ask();
    expect(answer.status).toBe(502);
    expect(await answer.text()).toBe('{"code":"bff_unreachable"}');
  });
});
