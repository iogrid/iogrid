/** What somebody waits for is asked and taken back with the address of his login, whatever the browser sends. */
import { NextRequest } from "next/server";
import { afterEach, expect, it, vi } from "vitest";

import { DELETE } from "@/app/api/v1/me/wishes/[what]/route";
import { GET } from "@/app/api/v1/me/wishes/route";

const who = vi.hoisted(() => ({ session: null as object | null }));
vi.mock("@/lib/auth", () => ({ auth: async () => who.session }));
afterEach(() => {
  vi.unstubAllEnvs();
  vi.unstubAllGlobals();
});

it("is passed on for whoever is signed in, and for nobody else", async () => {
  vi.stubEnv("IOGRID_GATEWAY_BFF_URL", "http://bff");
  vi.stubEnv("IOGRID_SERVICE_TOKEN", "s3cret");
  const sent: string[] = [];
  vi.stubGlobal("fetch", async (url: string | URL, init: RequestInit) => {
    sent.push(`${init.method} ${String(url)} ${new Headers(init.headers).get("x-iogrid-user-email")}`);
    return init.method === "GET" ? Response.json({ wishes: ["box"] }) : new Response(null, { status: 204 });
  });
  const at = "http://localhost/api/v1/me/wishes";
  const of = (method: string, path = "") => new NextRequest(at + path, { method, headers: { "x-iogrid-user-email": "eve@example.org" } });
  who.session = null;
  expect([(await GET(of("GET"))).status, (await DELETE(of("DELETE", "/box"))).status]).toEqual([401, 401]);
  expect(sent).toEqual([]);
  who.session = { user: { id: "11111111-1111-4111-8111-111111111111", email: "ann@example.org" } };
  expect(await (await GET(of("GET"))).json()).toEqual({ wishes: ["box"] });
  expect((await DELETE(of("DELETE", "/box"))).status).toBe(204);
  expect(sent).toEqual(["GET http://bff/api/v1/me/wishes ann@example.org", "DELETE http://bff/api/v1/me/wishes/box ann@example.org"]);
});
