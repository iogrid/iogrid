// @vitest-environment node
/** What somebody earns is added in one workspace, the first one that is his own, and only to what is his. The website says which. */
import { afterEach, beforeEach, expect, it, vi } from "vitest";

vi.mock("@/lib/auth", () => ({ auth: vi.fn() }));
vi.mock("next/server", async (original) => ({ ...(await original<object>()), after: () => {} }));

import { NextRequest } from "next/server";

import { POST as init } from "@/app/api/customer/workspaces/init/route";
import { GET as earnings } from "@/app/api/v1/provide/earnings/route";
import { auth } from "@/lib/auth";

const HIM = "11111111-1111-4111-8111-111111111111";
const HER = "22222222-2222-4222-8222-222222222222";
/** As identity-svc has them: the newest first. */
let list: { id: string; name: string; owner_user_id: string }[];

beforeEach(() => {
  vi.stubEnv("IOGRID_SERVICE_TOKEN", "service");
  vi.stubGlobal("fetch", async (_url: string, init: RequestInit) =>
    Response.json(init.method === "GET" ? { workspaces: list } : { id: "new", name: "a", owner_user_id: HIM }),
  );
  vi.mocked(auth as unknown as () => Promise<unknown>).mockResolvedValue({ user: { id: HIM, email: "a@example.org" } });
});
afterEach(() => {
  vi.unstubAllEnvs();
  vi.unstubAllGlobals();
});

const answer = async () => {
  const { workspace_id, workspaces } = await (await init()).json();
  return [workspace_id, workspaces.map((w: { id: string; own?: boolean }) => `${w.id}${w.own ? " own" : ""}`)];
};

it("is the first of his own, and only that one", async () => {
  list = [
    { id: "of a company", name: "c", owner_user_id: HER },
    { id: "his second", name: "b", owner_user_id: HIM },
    { id: "his first", name: "a", owner_user_id: HIM },
  ];
  expect(await answer()).toEqual(["his first", ["his first own", "his second", "of a company"]]);
});

it("is never one of somebody else", async () => {
  list = [{ id: "of a company", name: "c", owner_user_id: HER }];
  expect(await answer()).toEqual(["of a company", ["of a company"]]);
});

it("is the one that is made for him, and nobody hears who owns what", async () => {
  list = [];
  expect(await answer()).toEqual(["new", ["new own"]]);
  expect(await (await init()).text()).not.toContain("owner_user_id");
});

it("a page never shows what our own services say to each other, and the log has it", async () => {
  list = [];
  const log = vi.spyOn(console, "error").mockImplementation(() => {});
  const no = (status: number) => new Response('{"code":"internal","message":"table of identity-svc"}', { status });
  const upstream: Record<string, (method: string) => Promise<Response>> = {
    "502 list_failed": async () => no(500),
    "502 create_failed": async (method) => (method === "GET" ? Response.json({ workspaces: [] }) : no(500)),
    "502 identity_unreachable": async () => Promise.reject(new Error("connect to identity-svc:8080")),
    "401 unauthenticated": async () => no(401),
  };
  for (const [want, does] of Object.entries(upstream)) {
    log.mockClear();
    vi.stubGlobal("fetch", (_url: string, init: RequestInit) => does(init.method!));
    const answer = await init();
    const { code, message } = await answer.json();
    expect(`${answer.status} ${code}`).toBe(want);
    expect(message, want).toMatch(/^(This did not work just now\. Please try again in a few minutes\.|Please sign in again\.)$/);
    expect(log.mock.calls.join(), want).toContain("identity-svc");
  }
  vi.stubEnv("IOGRID_SERVICE_TOKEN", "");
  expect((await (await init()).json()).message).not.toContain("IOGRID_SERVICE_TOKEN");
  log.mockRestore();
});

it("the earnings come only to a page that is about whoever is signed in now", async () => {
  list = [];
  expect((await (await init()).json()).person).toBe(HIM);
  const gateway = vi.fn(async () => Response.json({ share: 85 }));
  vi.stubGlobal("fetch", gateway);
  const ask = (query: string) => earnings(new NextRequest(`http://localhost/api/v1/provide/earnings${query}`));
  const refused = await ask(`?person=${HER}`);
  expect(refused.status).toBe(403);
  expect(await refused.json()).toMatchObject({ code: "other_person" });
  expect(gateway).not.toHaveBeenCalled();
  expect((await ask(`?person=${HIM}`)).status).toBe(200);
  expect((await ask("")).status, "the page of the earnings is about whoever it is").toBe(200);
});
