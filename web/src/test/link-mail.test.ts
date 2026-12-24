// @vitest-environment node
import { beforeEach, describe, expect, it, vi } from "vitest";

const did = vi.hoisted(() => ({
  steps: [] as string[],
  later: [] as (() => Promise<void>)[],
  leaves: true,
  verify: undefined as Error | undefined,
  send: undefined as Error | undefined,
}));
const step = (what: string, fails?: Error) => {
  did.steps.push(what);
  if (fails) throw fails;
};
vi.mock("next/server", () => ({ after: (task: () => Promise<void>) => did.later.push(task) }));
vi.mock("nodemailer", () => ({ createTransport: () => ({ verify: async () => step("verify", did.verify) }) }));
// The mail of NextAuth itself; scripts/test-web-from-files.mjs has the real one.
vi.mock("next-auth/providers/nodemailer", () => ({
  default: () => ({
    sendVerificationRequest: async ({ identifier }: { identifier: string }) => step(`send to ${identifier}`, did.send),
  }),
}));
vi.mock("@/lib/sign-in-mail", () => ({
  countedMail: async (email: string, place: string) => ({
    leaves: async () => {
      step(`may it leave: ${email}, ${place}`);
      return did.leaves;
    },
    failed: async (left: boolean) => step(`failed, left: ${left}`),
  }),
}));

import { mailLink } from "@/lib/link-mail";

const ask = () =>
  mailLink({
    identifier: "a@example.org",
    url: "http://localhost/api/auth/callback/nodemailer?token=secret",
    provider: { server: { host: "mail" }, from: "no-reply@example.org" },
    theme: {},
  } as never);
const afterTheAnswer = () => Promise.all(did.later.map((task) => task()));

beforeEach(() => {
  Object.assign(did, { steps: [], later: [], leaves: true, verify: undefined, send: undefined });
});

describe("a sign-in link", () => {
  it("leaves after the answer, and identity-svc is asked only then", async () => {
    await expect(ask()).resolves.toBeUndefined();
    expect(did.steps).toEqual(["verify"]);
    await afterTheAnswer();
    expect(did.steps).toEqual(["verify", "may it leave: a@example.org, website", "send to a@example.org"]);
  });

  it("stays here when identity-svc says so, and the person sees no difference", async () => {
    did.leaves = false;
    await expect(ask()).resolves.toBeUndefined();
    expect(did.steps).toEqual(["verify"]);
    await afterTheAnswer();
    expect(did.steps).toEqual(["verify", "may it leave: a@example.org, website"]);
  });

  it("does not count when the mail server is away, and everybody is told", async () => {
    did.verify = new Error("connect ECONNREFUSED");
    await expect(ask()).rejects.toThrow("ECONNREFUSED");
    expect(did.steps).toEqual(["verify", "failed, left: false"]);
    expect(did.later).toHaveLength(0);
  });

  it("does not count when the mail server refuses it, which is in the log", async () => {
    const log = vi.spyOn(console, "error").mockImplementation(() => {});
    did.send = new Error("452 no room for a@example.org");
    await ask();
    await afterTheAnswer();
    const said = log.mock.calls.flat().join(" ");
    log.mockRestore();
    expect(did.steps.at(-1)).toBe("failed, left: true");
    expect(said).toContain("452 no room");
    expect(said).not.toContain("a@example.org");
    expect(said).not.toContain("secret");
  });
});
