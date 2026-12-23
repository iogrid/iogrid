// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";

import { keepSession } from "@/auth.config";
import { plainAddress } from "@/lib/address";
import { addressIsProven } from "@/lib/google-oauth";
import { apiUrl, proxyEndpoint, siteUrl } from "@/lib/hosts";
import { SignInRefused, signInAtIdentity } from "@/lib/identity";
import { mailServer } from "@/lib/mail-server";
import { afterMail, signInMessage } from "@/lib/sign-in-message";

afterEach(() => {
  vi.unstubAllEnvs();
  vi.unstubAllGlobals();
});

describe("signInAtIdentity", () => {
  const ID = "11111111-2222-4333-8444-555555555555";
  function answer(status: number, body: unknown = {}) {
    const fetcher = vi.fn(async (_url: string, _init: RequestInit) =>
      Response.json(body, { status }),
    );
    vi.stubGlobal("fetch", fetcher);
    vi.stubEnv("IOGRID_IDENTITY_SVC_URL", "http://identity/");
    vi.stubEnv("IOGRID_SERVICE_TOKEN", "service");
    return fetcher;
  }
  const person = { kind: "magic_link", email: "a@example.org" } as const;

  it("returns the id of identity-svc", async () => {
    const fetcher = answer(200, { id: ID, created: true });
    await expect(signInAtIdentity({ ...person, webId: ID })).resolves.toBe(ID);
    const [url, init] = fetcher.mock.calls[0]!;
    expect(url).toBe("http://identity/internal/v1/users/sign-in");
    expect(init.headers).toMatchObject({ authorization: "Bearer service" });
    expect(JSON.parse(init.body as string)).toEqual({
      kind: "magic_link",
      email: "a@example.org",
      email_verified: true,
      name: "",
      picture: "",
      web_id: ID,
    });
  });

  it("leaves out an old id that is no UUID", async () => {
    const fetcher = answer(200, { id: ID });
    await signInAtIdentity({ ...person, webId: "clx123" });
    expect(fetcher.mock.calls[0]![1].body).not.toContain("web_id");
  });

  it("tells a refusal from a failure", async () => {
    answer(409);
    await expect(signInAtIdentity(person)).rejects.toBeInstanceOf(SignInRefused);
    answer(503);
    const err = await signInAtIdentity(person).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(Error);
    expect(err).not.toBeInstanceOf(SignInRefused);
  });
});

describe("the session", () => {
  it("ends when its id is not one of identity-svc", () => {
    const old = { uid: "id-of-the-website", email: "a@example.org" };
    expect(keepSession(old)).toBeNull();
    const now = { ...old, idp: "identity-svc" };
    expect(keepSession(now)).toBe(now);
  });
});

describe("plainAddress", () => {
  it("gives every spelling of an address the same form", () => {
    expect(plainAddress(" Kate.O'Hara+x@Example.org ")).toBe("kate.o'hara+x@example.org");
    expect(plainAddress("jürgen@bücher.example")).toBe("jürgen@bücher.example");
  });

  it("refuses what the mail server or identity-svc could read as another address", () => {
    for (const typed of [
      "",
      "kate",
      "kate@",
      "@example.org",
      // White space for Go, not for JavaScript.
      "\u0085kate@example.org",
      "kate@example.org\u0085",
      "ka\u200bte@example.org",
      "kate @example.org",
      "kate@example.org\nother@example.org",
      "kate@example.org,other@example.org",
      "kate@example.org@other.example",
      '"kate@example.org x"@other.example',
      "Kate <kate@example.org>",
    ]) {
      expect(() => plainAddress(typed), JSON.stringify(typed)).toThrow();
    }
    expect(() => plainAddress(undefined as unknown as string)).toThrow();
  });
});

describe("addressIsProven", () => {
  it("needs the word of Google for a Google account", () => {
    const google = { provider: "google" };
    const says = (email_verified?: boolean) =>
      addressIsProven({ account: google, profile: { email_verified } });
    expect(says(true)).toBe(true);
    expect(says(false)).toBe(false);
    expect(says()).toBe(false);
    expect(addressIsProven({ account: { provider: "nodemailer" } })).toBe(true);
  });
});

describe("mailServer", () => {
  it("sends no login without a user", () => {
    vi.stubEnv("EMAIL_SERVER_HOST", "mail");
    vi.stubEnv("EMAIL_SERVER_USER", "");
    vi.stubEnv("EMAIL_SERVER_PASSWORD", "");
    expect(mailServer()).toEqual({
      host: "mail",
      port: 587,
      requireTLS: false,
      auth: null,
    });
  });

  it("needs TLS for a login", () => {
    vi.stubEnv("EMAIL_SERVER_USER", "web");
    vi.stubEnv("EMAIL_SERVER_PASSWORD", "pass");
    expect(mailServer()).toMatchObject({
      requireTLS: true,
      auth: { user: "web", pass: "pass" },
    });
  });
});

describe("afterMail", () => {
  it("goes on to the page of NextAuth when the mail was sent", async () => {
    const page = "/api/auth/verify-request?provider=nodemailer";
    await expect(afterMail("/customer", async () => page)).resolves.toBe(page);
  });

  it("says that there is no link", async () => {
    const page = "/account?callbackUrl=%2Fcustomer&error=MailNotSent";
    for (const send of [
      async () => "http://localhost/account?error=Configuration",
      async () => {
        throw new Error("no server");
      },
    ]) {
      await expect(afterMail("/customer", send)).resolves.toBe(page);
    }
    expect(signInMessage("MailNotSent")).toContain("could not send you a sign-in link");
    expect(signInMessage(undefined)).toBeUndefined();
  });
});

describe("the addresses that pages show", () => {
  it("are those of iogrid.org without a setting", () => {
    for (const name of [
      "AUTH_URL",
      "NEXTAUTH_URL",
      "IOGRID_API_URL",
    ]) {
      vi.stubEnv(name, "");
    }
    vi.stubEnv("PROXY_ENDPOINT", undefined);
    expect(siteUrl()).toBe("https://iogrid.org");
    expect(apiUrl()).toBe("https://api.iogrid.org");
    expect(proxyEndpoint()).toBe("proxy.iogrid.org:443");
  });

  it("are read when they are asked for", () => {
    vi.stubEnv("AUTH_URL", "https://grid.example/api/auth");
    vi.stubEnv("IOGRID_API_URL", "https://api.grid.example/");
    vi.stubEnv("PROXY_ENDPOINT", "proxy.grid.example:8443");
    expect(siteUrl()).toBe("https://grid.example");
    expect(apiUrl()).toBe("https://api.grid.example");
    expect(proxyEndpoint()).toBe("proxy.grid.example:8443");
    // This installation has no proxy.
    vi.stubEnv("PROXY_ENDPOINT", "");
    expect(proxyEndpoint()).toBe("");
  });
});
