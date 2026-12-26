// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const now = Date.parse("2030-01-01T00:00:00Z");
const seconds = (n: number) => vi.setSystemTime(now + n * 1_000);

let whileInvited: typeof import("@/lib/invited").whileInvited;
let answer: () => Response;
const asked = vi.fn(async (_url: string, _init: RequestInit) => answer());
const says = (status: number) => (answer = () => new Response(null, { status }));
const away = () =>
  (answer = () => {
    throw new TypeError("fetch failed");
  });

const ann = { email: "ann@example.org", uid: "1", idp: "identity-svc" };

vi.mock("next/headers", () => ({ headers: async () => new Headers() }));
vi.mock("next/server", () => ({ after: () => {} }));

beforeEach(async () => {
  vi.resetModules(); // nobody is known yet
  vi.useFakeTimers({ toFake: ["Date"] });
  seconds(0);
  asked.mockClear();
  vi.stubGlobal("fetch", asked);
  vi.stubEnv("IOGRID_PRIVATE_BETA", "true");
  vi.stubEnv("IOGRID_IDENTITY_SVC_URL", "http://identity/");
  vi.stubEnv("IOGRID_SERVICE_TOKEN", "service");
  vi.spyOn(console, "warn").mockImplementation(() => {});
  vi.spyOn(console, "error").mockImplementation(() => {});
  ({ whileInvited } = await import("@/lib/invited"));
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllEnvs();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("a session while the website is closed", () => {
  it("goes on for an invited person, and identity-svc is asked twice a minute", async () => {
    says(204);
    expect(await whileInvited(ann)).toBe(ann);
    const [url, init] = asked.mock.calls[0]!;
    expect(url).toBe("http://identity/internal/v1/invited");
    expect(init).toMatchObject({ method: "POST", redirect: "error", body: '{"email":"ann@example.org"}' });
    expect(init.headers).toMatchObject({ authorization: "Bearer service" });
    seconds(29);
    expect(await whileInvited(ann)).toBe(ann);
    expect(asked).toHaveBeenCalledTimes(1);
    seconds(31);
    expect(await whileInvited(ann)).toBe(ann);
    expect(asked).toHaveBeenCalledTimes(2);
  });

  it("ends within half a minute after a person is taken off the list, and goes on at once when she is back", async () => {
    says(204);
    await whileInvited(ann);
    says(403);
    seconds(31);
    expect(await whileInvited(ann)).toBeNull();
    away(); // the yes of a moment ago is worth nothing now
    expect(await whileInvited(ann)).toBeNull();
    says(204);
    expect(await whileInvited(ann)).toBe(ann);
  });

  it("is none for a person who was never invited, or has no address", async () => {
    says(403);
    expect(await whileInvited({ ...ann, email: "stranger@example.org" })).toBeNull();
    expect(await whileInvited({ uid: "1", idp: "identity-svc" })).toBeNull();
    expect(asked.mock.calls.map(([, init]) => init.body)).toEqual(['{"email":"stranger@example.org"}', '{"email":""}']);
  });

  it("knows each person by herself", async () => {
    says(204);
    await whileInvited(ann);
    says(403);
    expect(await whileInvited({ ...ann, email: "stranger@example.org" })).toBeNull();
  });

  it.each([["identity-svc is away", away], ["its answer is no answer", () => says(500)], ["it does not know the question", () => says(404)], ["the token is wrong", () => says(401)]])(
    "goes on for five minutes when %s, and only for somebody who was invited",
    async (_what, broken) => {
      says(204);
      await whileInvited(ann);
      broken();
      expect(await whileInvited({ ...ann, email: "stranger@example.org" })).toBeNull();
      seconds(299);
      expect(await whileInvited(ann)).toBe(ann);
      seconds(301);
      expect(await whileInvited(ann)).toBeNull();
    },
  );
});

it("nobody is asked about while the website is open, or without a session", async () => {
  says(403);
  expect(await whileInvited(null)).toBeNull();
  for (const open of ["false", ""]) {
    vi.stubEnv("IOGRID_PRIVATE_BETA", open);
    expect(await whileInvited(ann)).toBe(ann);
  }
  expect(asked).not.toHaveBeenCalled();
});
