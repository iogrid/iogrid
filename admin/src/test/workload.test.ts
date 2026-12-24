// @vitest-environment node
import { mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { createServer, type RequestListener } from "node:http";
import type { AddressInfo } from "node:net";
import { tmpdir } from "node:os";
import path from "node:path";
import { NextRequest } from "next/server";
import { afterAll, afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("@/lib/auth", () => ({ auth: vi.fn() }));

import { auth } from "@/lib/auth";
import { proxyToBff } from "@/lib/bff-proxy";
import { workloadHeader } from "@/lib/workload";

// web/ and admin/ have the same copy of this test, too.
const HEADER = "x-iogrid-workload";
const dir = mkdtempSync(path.join(tmpdir(), "workload-"));
const token = (text: string) => writeFileSync(path.join(dir, "gateway-bff"), text);
afterAll(() => rmSync(dir, { recursive: true }));

let warn: ReturnType<typeof vi.spyOn>;
beforeEach(() => {
  vi.useFakeTimers({ toFake: ["Date"], now: Date.now() + 86_400_000 * ++day });
  warn = vi.spyOn(console, "warn").mockImplementation(() => {});
  vi.stubEnv("IOGRID_WORKLOAD_DIR", dir);
  vi.stubEnv("IOGRID_SERVICE_TOKEN", "service");
  vi.stubEnv("IOGRID_GATEWAY_BFF_URL", "http://bff.test");
  vi.stubEnv("IOGRID_ADMIN_EMAILS", "a@example.org");
  vi.mocked(auth as unknown as () => Promise<unknown>).mockResolvedValue({
    user: { id: "11111111-1111-4111-8111-111111111111", email: "a@example.org" },
  });
});
let day = 0;
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllEnvs();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("workloadHeader", () => {
  it("has the token that is in the file now", async () => {
    token("a.b-1.c_2\n");
    expect(await workloadHeader("gateway-bff")).toEqual({ [HEADER]: "a.b-1.c_2" });
    token("d.e.f");
    expect(await workloadHeader("gateway-bff")).toEqual({ [HEADER]: "d.e.f" });
    expect(warn).not.toHaveBeenCalled();
  });

  it("is empty without a good file, and says so once an hour without its content", async () => {
    for (const bad of ["", "\n", "s3cr3t s3cr3t", "s3cr3t\r\nx: y", "s3cr3t\u00e9", "s".repeat(8193)]) {
      token(bad);
      expect(await workloadHeader("gateway-bff")).toEqual({});
    }
    expect(warn).toHaveBeenCalledTimes(1);
    vi.setSystemTime(Date.now() + 3_600_000);
    expect(await workloadHeader("gateway-bff")).toEqual({});
    expect(warn).toHaveBeenCalledTimes(2);
    expect(await workloadHeader("identity-svc")).toEqual({}); // no such file
    expect(warn).toHaveBeenCalledTimes(3);
    expect(warn.mock.calls.flat().join()).not.toMatch(/s3cr3t|sss/);
  });
});

describe("the bridge to gateway-bff", () => {
  const request = (headers?: Record<string, string>) =>
    new NextRequest("http://site.test/api/v1/x", { headers });
  function upstream(answer: (init: RequestInit) => Response) {
    const fetcher = vi.fn(async (_url: string, init: RequestInit) => {
      new Headers(init.headers); // as the real one, which refuses what is no header
      return answer(init);
    });
    vi.stubGlobal("fetch", fetcher);
    return () => new Headers(fetcher.mock.lastCall![1].headers).get(HEADER);
  }
  const everything = async (r: Response) =>
    JSON.stringify([r.status, r.statusText, ...r.headers]) + (await r.text());

  it("shows the token to gateway-bff and to no browser", async () => {
    token("s3cr3t.s3cr3t.s3cr3t");
    for (const status of [200, 403, 500]) {
      for (const stream of [false, true]) {
        const sent = upstream(() => Response.json({ a: 1 }, { status }));
        const answer = await proxyToBff(request(), { stream });
        expect(answer.status).toBe(status);
        expect(sent()).toBe("s3cr3t.s3cr3t.s3cr3t");
        expect(await everything(answer)).not.toContain("s3cr3t");
      }
    }
    upstream(() => {
      throw new Error("ECONNREFUSED");
    });
    const away = await everything(await proxyToBff(request()));
    expect(away).toContain("ECONNREFUSED");
    expect(away).not.toContain("s3cr3t");
  });

  it("goes on without a good one, and passes none on from a browser", async () => {
    for (const bad of ["", "s3cr3t s3cr3t", "s3cr3t\nx"]) {
      token(bad);
      const sent = upstream(() => Response.json({ a: 1 }));
      const answer = await proxyToBff(request({ [HEADER]: "from.a.browser" }));
      expect(answer.status).toBe(200);
      expect(sent()).toBeNull();
      expect(await everything(answer)).not.toContain("s3cr3t");
    }
  });
});

it("follows no redirect: the token is for gateway-bff alone", async () => {
  token("s3cr3t.s3cr3t.s3cr3t");
  const seen: unknown[] = [];
  const serve = async (answer: RequestListener) => {
    const server = createServer((req, res) => {
      seen.push(req.headers[HEADER]);
      answer(req, res);
    });
    await new Promise<void>((ready) => server.listen(0, "127.0.0.1", ready));
    return { server, url: `http://127.0.0.1:${(server.address() as AddressInfo).port}` };
  };
  const other = await serve((_req, res) => res.end("{}"));
  const bff = await serve((_req, res) => res.writeHead(307, { location: other.url }).end());
  vi.stubEnv("IOGRID_GATEWAY_BFF_URL", bff.url);
  try {
    for (const stream of [false, true]) {
      const answer = await proxyToBff(new NextRequest("http://site.test/api/v1/x"), { stream });
      expect(answer.status).toBe(502);
    }
    expect(seen).toEqual(["s3cr3t.s3cr3t.s3cr3t", "s3cr3t.s3cr3t.s3cr3t"]);
  } finally {
    bff.server.close();
    other.server.close();
  }
});

// What a browser loads begins at the files with "use client".
it("no file for the browser takes it in", () => {
  const src = path.join(process.cwd(), "src");
  const files = new Map(
    readdirSync(src, { recursive: true, encoding: "utf8" })
      .filter((f) => /\.tsx?$/.test(f) && !f.includes("test"))
      .map((f) => [f.replace(/(\/index)?\.tsx?$/, ""), readFileSync(path.join(src, f), "utf8")]),
  );
  const seen = new Set<string>();
  const follow = (name: string) => {
    if (seen.has(name) || !files.has(name)) return;
    seen.add(name);
    for (const [, from] of files.get(name)!.matchAll(/^(?:import|export)\b(?! type\b)[^;]*?["']([^"']+)["']/gm)) {
      follow(from!.startsWith("@/") ? from!.slice(2) : path.join(path.dirname(name), from!));
    }
  };
  for (const [name, text] of files) if (/^["']use client["']/m.test(text)) follow(name);
  expect(files.has("lib/workload")).toBe(true);
  expect(seen).toContain("lib/api"); // so it does follow
  expect(seen).not.toContain("lib/workload");
});
