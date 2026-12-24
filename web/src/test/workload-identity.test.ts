// @vitest-environment node
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { afterAll, afterEach, beforeEach, expect, it, vi } from "vitest";

vi.mock("@/lib/auth", () => ({ auth: vi.fn() }));
vi.mock("next/headers", () => ({ headers: async () => new Headers() }));
vi.mock("next/server", async (original) => ({ ...(await original<object>()), after: () => {} }));

import { POST as init } from "@/app/api/customer/workspaces/init/route";
import { auth } from "@/lib/auth";
import { signInAtIdentity } from "@/lib/identity";
import { countedMail, mayMailLink } from "@/lib/sign-in-mail";

// All calls to identity-svc show who makes them, and follow no redirect with it; the
// bridge to gateway-bff is in workload.test.ts.
const dir = mkdtempSync(path.join(tmpdir(), "workload-"));
afterAll(() => rmSync(dir, { recursive: true }));
let status: number | undefined; // of an answer without a body
const sent = vi.fn((_header: string | null, _redirect?: RequestRedirect) => {});

beforeEach(() => {
  writeFileSync(path.join(dir, "identity-svc"), "s3cr3t.i.d");
  vi.stubEnv("IOGRID_WORKLOAD_DIR", dir);
  vi.stubEnv("IOGRID_SERVICE_TOKEN", "service");
  vi.stubGlobal("fetch", async (_url: string, init: RequestInit) => {
    sent(new Headers(init.headers).get("x-iogrid-workload"), init.redirect);
    if (status) return new Response(null, { status });
    return Response.json(init.method === "GET" ? { workspaces: [] } : { id: "w1", name: "a" });
  });
  vi.mocked(auth as unknown as () => Promise<unknown>).mockResolvedValue({
    user: { id: "11111111-1111-4111-8111-111111111111", email: "a@example.org" },
  });
});
afterEach(() => {
  vi.unstubAllEnvs();
  vi.unstubAllGlobals();
  sent.mockClear();
  status = undefined;
});

it("a sign-in shows it", async () => {
  await signInAtIdentity({ kind: "magic_link", email: "a@example.org" });
  expect(sent.mock.calls).toEqual([["s3cr3t.i.d", "error"]]);
});

it("the three questions about a mail with a sign-in link show it", async () => {
  status = 202;
  await mayMailLink("a@example.org", "website");
  const counted = await countedMail("a@example.org", "website");
  status = 204;
  await counted.leaves();
  await counted.failed();
  expect(sent.mock.calls).toEqual(Array(3).fill(["s3cr3t.i.d", "error"]));
});

it("the list of workspaces and a new one show it, and the browser does not get it", async () => {
  const answer = await init();
  expect(answer.status).toBe(200);
  expect(sent.mock.calls).toEqual([["s3cr3t.i.d", "error"], ["s3cr3t.i.d", "error"]]);
  expect(JSON.stringify([...answer.headers]) + (await answer.text())).not.toContain("s3cr3t");
});
