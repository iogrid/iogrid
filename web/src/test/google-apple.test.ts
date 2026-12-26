// @vitest-environment node
import { createPublicKey, generateKeyPairSync } from "node:crypto";
import { mkdtempSync, rmSync, unlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";

import { decodeProtectedHeader, jwtVerify } from "jose";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { appleSecret, cookiesForApple, fromApple, googleAndApple, runsMailbox } from "@/lib/google-apple";
import { signInKeys } from "@/lib/sign-in-keys";

// How people sign in with them is in tests/journey/google-apple.journey.ts.

const pem = (curve: string) =>
  generateKeyPairSync("ec", { namedCurve: curve }).privateKey.export({ type: "pkcs8", format: "pem" }).toString();
const KEY = pem("prime256v1");
const APPLE = {
  "apple-services-id": "org.example.web",
  "apple-team-id": "TEAM000001",
  "apple-key-id": "KEY0000001",
  "apple-key.p8": KEY,
};

let dir: string;
const store = (files: Record<string, string>) =>
  Object.entries(files).forEach(([name, value]) => writeFileSync(path.join(dir, name), `${value}\n`));
const ways = async () => googleAndApple(await signInKeys()).map((p) => (typeof p === "function" ? p() : p).id);
const googleKeys = async () => (await signInKeys()).google;
const appleKeys = async () => (await signInKeys()).apple;

beforeEach(() => {
  dir = mkdtempSync(path.join(tmpdir(), "sign-in-"));
  vi.stubEnv("IOGRID_SIGN_IN_DIR", dir);
  vi.stubEnv("GOOGLE_CLIENT_ID", "phase0-placeholder");
  vi.stubEnv("GOOGLE_CLIENT_SECRET", "phase0-placeholder");
});
afterEach(() => {
  vi.unstubAllEnvs();
  rmSync(dir, { recursive: true });
});

describe("the keys", () => {
  it("open a way to sign in while the website runs, and close it again", async () => {
    expect(await ways()).toEqual([]);
    expect(cookiesForApple(await signInKeys())).toEqual({});
    store({ "google-client-id": "an-id", "google-client-secret": "a-secret" });
    expect(await ways()).toEqual(["google"]);
    expect(await googleKeys()).toEqual({ clientId: "an-id", clientSecret: "a-secret" });
    store(APPLE);
    expect(await ways()).toEqual(["google", "apple"]);
    expect(cookiesForApple(await signInKeys())).toHaveProperty("cookies.callbackUrl");
    unlinkSync(path.join(dir, "google-client-id"));
    unlinkSync(path.join(dir, "apple-key.p8"));
    expect(await ways()).toEqual([]);
  });

  it("of Google may also be settings, but no placeholders and no half", async () => {
    vi.stubEnv("GOOGLE_CLIENT_ID", "an-id");
    expect(await googleKeys()).toBeUndefined();
    vi.stubEnv("GOOGLE_CLIENT_SECRET", "a-secret");
    expect(await googleKeys()).toEqual({ clientId: "an-id", clientSecret: "a-secret" });
    store({ "google-client-id": "another-id" }); // never one half of each
    expect((await googleKeys())?.clientId).toBe("an-id");
  });

  it.each(Object.keys(APPLE))("of Apple are all there or none: %s", async (file) => {
    store({ ...APPLE, [file]: "" });
    expect(await appleKeys()).toBeUndefined();
  });

  it.each([
    ["a key of another kind", pem("secp384r1")],
    ["half a key", KEY.slice(0, 80)],
    ["the public key", createPublicKey(KEY).export({ type: "spki", format: "pem" }).toString()],
  ])("of Apple are no keys with %s", async (_what, key) => {
    store({ ...APPLE, "apple-key.p8": key });
    expect(await appleKeys()).toBeUndefined();
  });
});

it("makes a password for Apple that is signed, says who we are, and is good for minutes", async () => {
  store(APPLE);
  const secret = await appleSecret((await appleKeys())!);
  expect(decodeProtectedHeader(secret)).toEqual({ alg: "ES256", kid: "KEY0000001" });
  const { payload } = await jwtVerify(secret, createPublicKey(KEY));
  expect(payload).toEqual({
    iss: "TEAM000001",
    sub: "org.example.web",
    aud: "https://appleid.apple.com",
    iat: expect.any(Number),
    exp: payload.iat! + 300,
  });
});

it("believes Google about the mailboxes that Google runs, and about no other", () => {
  const runs = (host: string, hd?: string) => runsMailbox({ email: `a@${host}`, hd });
  expect([runs("gmail.com"), runs("GoogleMail.com"), runs("example.org", "example.org")]).toEqual([true, true, true]);
  for (const [host, hd] of [["example.org"], ["example.org", ""], ["notgmail.com"], ["gmail.com.example.org"]] as const) {
    expect(runs(host, hd)).toBe(false);
  }
  expect(runsMailbox()).toBe(false);
});

describe("fromApple", () => {
  const email = "a@example.org";

  it("reads yes and no in both of Apple's forms, and nothing else as a yes", () => {
    for (const said of [true, "true"]) {
      expect(fromApple({ email, email_verified: said, is_private_email: said } as never)).toMatchObject({
        email,
        email_verified: true,
        hidden: true,
      });
    }
    for (const said of [undefined, false, "false", "True", 1, {}]) {
      expect(fromApple({ email, email_verified: said } as never)).toMatchObject({ email_verified: false, hidden: false });
    }
    expect(fromApple()).toMatchObject({ email_verified: false, name: null });
  });

  it("takes a name that is one, and no more than that", () => {
    const name = (user: unknown) => fromApple({ user } as never).name;
    expect(name({ name: { firstName: "Ann", lastName: "Example" } })).toBe("Ann Example");
    expect(name({ name: { firstName: " Ann\n\u202e ", lastName: null } })).toBe("Ann");
    expect(name({ name: { firstName: "я".repeat(200) } })).toBe("я".repeat(100));
    for (const none of [undefined, null, "Ann", {}, { name: null }, { name: { firstName: { a: 1 } } }]) {
      expect(name(none)).toBeNull();
    }
  });
});
