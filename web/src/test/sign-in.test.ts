// @vitest-environment node
import { AuthError } from "next-auth";
import { afterEach, describe, expect, it, vi } from "vitest";

import { authConfig, keepSession } from "@/auth.config";
import { plainAddress } from "@/lib/address";
import { addressIsProven, provenPerson } from "@/lib/google-oauth";
import { apiUrl, proxyEndpoint, siteUrl } from "@/lib/hosts";
import { SignInRefused, signInAtIdentity } from "@/lib/identity";
import { mailServer } from "@/lib/mail-server";
import { organizationButton, organizationProviders } from "@/lib/organization";
import { countedMail, mayMailLink, withStatus } from "@/lib/sign-in-mail";
import { afterMail, signInMessage } from "@/lib/sign-in-message";

const person = vi.hoisted(() => ({ headers: new Headers() }));
vi.mock("next/headers", () => ({ headers: async () => person.headers }));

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
    expect(plainAddress("ju\u0308rgen@example.org")).toBe("jürgen@example.org");
    expect(plainAddress("ｋａｔｅ@example.org")).toBe("kate@example.org");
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
      "kate＠example.org@other.example",
      '"kate@example.org x"@other.example',
      "Kate <kate@example.org>",
    ]) {
      expect(() => plainAddress(typed), JSON.stringify(typed)).toThrow();
    }
    expect(() => plainAddress(undefined as unknown as string)).toThrow();
  });
});

describe("addressIsProven", () => {
  const email = "a@example.org";

  it.each([
    ["google", false],
    ["organization", "/account?error=AddressNotProven"],
    ["one that somebody adds later", false],
  ])("needs the word of the provider: %s", (provider, no) => {
    const says = (profile?: object) => addressIsProven({ account: { provider }, profile });
    expect(says({ email, email_verified: true })).toBe(true);
    expect(says({ email, email_verified: false })).toBe(no);
    expect(says({ email, email_verified: "true" })).toBe(no);
    expect(says({ email })).toBe(no);
    for (const odd of [` ${email}`, `${email},b@example.org`, `"a"@example.org`, "a", "fran\u212a@example.org"]) {
      expect(says({ email: odd, email_verified: true })).toBe(no);
    }
    expect(says({ email_verified: true })).toBe(no);
    expect(says()).toBe(no);
  });

  it("is always so for a link by email", () => {
    expect(addressIsProven({ account: { provider: "nodemailer" } })).toBe(true);
  });

  it("has a message for the person", () => {
    expect(signInMessage("AddressNotProven")).toContain("has not given us a verified email address");
  });
});

describe("provenPerson", () => {
  it("is who the provider says now, not who the website's table has", () => {
    const user = { email: "a@example.org", name: "Who had it before", image: "https://old.example" };
    const nobody = { email: "", name: null, picture: null };
    for (const provider of ["google", "organization"]) {
      const says = (profile?: object) => provenPerson({ account: { provider }, profile, user });
      expect(says({ email: "A@Example.org", name: "A Person", picture: "https://new.example", sub: "1" })).toEqual({
        email: "a@example.org",
        name: "A Person",
        picture: "https://new.example",
      });
      expect(says({ email: "a@example.org" })).toEqual({ ...nobody, email: "a@example.org" });
      expect(says()).toEqual(nobody);
    }
    expect(provenPerson({ account: { provider: "nodemailer" }, user })).toEqual({
      email: "a@example.org",
      name: "Who had it before",
      picture: "https://old.example",
    });
  });
});

describe("the log of NextAuth", () => {
  // As oauth4webapi, drizzle and nodemailer make them.
  const claims = { sub: "1", name: "A Person", email: "a@example.org" };
  const body = { access_token: "a-token", id_token: "e30.e30.e30" };
  const code = (text: string) => ({ code: text });

  it.each([
    [
      "a refused ID token",
      Object.assign(new Error('unexpected JWT "aud"', { cause: { claims, expected: "grid" } }), code("OAUTH_CLAIM")),
      'unexpected JWT "aud" OAUTH_CLAIM',
    ],
    [
      "an answer that is not in order",
      new Error('"response" body "id_token" property must be a string', { cause: { body } }),
      'body "id_token" property must be a string',
    ],
    [
      "a word of the issuer",
      Object.assign(new Error("the issuer says no", { cause: { ...body } }), { error: "invalid_client" }),
      "the issuer says no invalid_client",
    ],
    [
      "an answer that is no JSON",
      new Error("failed to parse", { cause: new SyntaxError(`"${body.access_token}" is not valid JSON`) }),
      "failed to parse SyntaxError",
    ],
    ["the same, one step nearer", new SyntaxError(`"${body.access_token}" is not valid JSON`), "SyntaxError"],
    [
      "a query",
      new Error(`Failed query: insert into "user"\nparams: 1,${claims.name},${claims.email}`, {
        cause: Object.assign(new Error(`Key (${claims.email}) exists`), code("23505")),
      }),
      'Failed query: insert into "user" 23505',
    ],
    ["a mail server", new Error(`550 <${claims.email}>: no such person`), "550 <…@…>: no such person"],
  ])("says what is wrong and not what was in it: %s", (_what, err, want) => {
    const log = vi.spyOn(console, "error").mockImplementation(() => {});
    // NextAuth puts what the error of the library carries beside it.
    authConfig.logger.error(new AuthError("", { cause: { err, ...(err.cause as object) } }));
    const line = log.mock.calls.flat().join(" ");
    log.mockRestore();
    expect(line).toContain("[auth][error] AuthError: ");
    expect(line).toContain(want);
    for (const secret of [...Object.values(claims).slice(1), ...Object.values(body)]) {
      expect(line).not.toContain(secret);
    }
  });
});

it("says in the log which word the issuer sent the person back with, and nothing else of it", () => {
  const log = vi.spyOn(console, "error").mockImplementation(() => {});
  const answer = { providerId: "organization", state: "a state", error_description: "not for A Person" };
  authConfig.logger.debug("OAuthCallbackError", { ...answer, error: "invalid_scope" });
  authConfig.logger.debug("OAuthCallbackError", { ...answer, error: "A Person" });
  authConfig.logger.debug("OAuthCallbackError", answer);
  authConfig.logger.debug("authorization result", { ...answer, error: "a_token" });
  authConfig.logger.debug("callback route error details");
  const lines = log.mock.calls.flat();
  log.mockRestore();
  expect(lines).toEqual(["[auth][error] OAuthCallbackError: the issuer says invalid_scope"]);
});

describe("the organization's issuer", () => {
  it("is not there without a setting", () => {
    vi.stubEnv("IOGRID_OIDC_ISSUER", "");
    expect(organizationProviders()).toEqual([]);
    expect(organizationButton()).toBeUndefined();
  });

  it("is a way to sign in when there is one", () => {
    vi.stubEnv("IOGRID_OIDC_ISSUER", "https://sign-in.example.org/realms/grid");
    expect(organizationProviders()).toMatchObject([
      {
        id: "organization",
        name: "Sign in with your organization",
        checks: ["pkce", "state", "nonce"],
      },
    ]);
    vi.stubEnv("IOGRID_OIDC_NAME", "Sign in with Example");
    expect(organizationButton()).toBe("Sign in with Example");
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

describe("a mail with a sign-in link", () => {
  function identity(answer: () => Promise<Response>) {
    const fetcher = vi.fn((_url: string, _init: RequestInit) => answer());
    vi.stubGlobal("fetch", fetcher);
    vi.stubEnv("IOGRID_IDENTITY_SVC_URL", "http://identity/");
    vi.stubEnv("IOGRID_SERVICE_TOKEN", "service");
    return fetcher;
  }
  const status = (n: number) => async () => new Response(null, { status: n });
  const away = () => Promise.reject(new TypeError("fetch failed", { cause: new Error("connect ECONNREFUSED") }));

  it("is counted by identity-svc before the link is made", async () => {
    for (const place of ["website", "console"] as const) {
      const fetcher = identity(status(204));
      await expect(mayMailLink("a@example.org", place)).resolves.toBe(true);
      const [url, init] = fetcher.mock.calls[0]!;
      expect(url).toBe("http://identity/internal/v1/sign-in-mails");
      expect(init).toMatchObject({ method: "POST", redirect: "error" });
      expect(init.headers).toMatchObject({ authorization: "Bearer service" });
      expect(JSON.parse(init.body as string)).toEqual({ email: "a@example.org", console: place === "console" });
    }
  });

  it("does not leave over the limit", async () => {
    identity(status(429));
    for (const place of ["website", "console"] as const) {
      await expect(mayMailLink("a@example.org", place)).resolves.toBe("/account?error=TooManyLinks");
    }
  });

  it("does not leave without an answer, from the console neither, and the log says why", async () => {
    const log = vi.spyOn(console, "error").mockImplementation(() => {});
    for (const answer of [status(200), status(400), status(404), status(503), away]) {
      identity(answer);
      for (const place of ["website", "console"] as const) {
        await expect(mayMailLink("a@example.org", place)).resolves.toBe("/account?error=MailNotSent");
      }
      const counted = await countedMail("a@example.org", "website");
      await expect(counted.leaves()).resolves.toBe(false);
    }
    const said = log.mock.calls.flat().join(" ");
    log.mockRestore();
    expect(said.match(/has not counted a mail/g)).toHaveLength(10);
    expect(said.match(/does not say whether a sign-in link may leave/g)).toHaveLength(5);
    expect(said).not.toContain("a@example.org");
  });

  it("is asked about again after the answer, with where the person is", async () => {
    const log = vi.spyOn(console, "error").mockImplementation(() => {});
    person.headers = new Headers({ "x-forwarded-for": "198.51.100.1, 203.0.113.7" });
    const counted = await countedMail("a@example.org", "website");
    person.headers = new Headers({ "x-forwarded-for": "192.0.2.1" }); // the request is over
    for (const [answer, leaves] of [[204, true], [429, false]] as const) {
      const fetcher = identity(status(answer));
      await expect(counted.leaves()).resolves.toBe(leaves);
      const [url, init] = fetcher.mock.calls[0]!;
      expect(url).toBe("http://identity/internal/v1/sign-in-mails/leaves");
      expect(init.headers).toMatchObject({
        authorization: "Bearer service",
        "x-forwarded-for": "198.51.100.1, 203.0.113.7",
      });
      expect(JSON.parse(init.body as string)).toMatchObject({ email: "a@example.org" });
    }
    expect(log).not.toHaveBeenCalled(); // identity-svc says it for all callers
    log.mockRestore();
  });

  it("is given back when it has not left", async () => {
    person.headers = new Headers({ "x-forwarded-for": "203.0.113.7" });
    for (const [place, left] of [["website", false], ["website", true], ["console", false]] as const) {
      const fetcher = identity(status(204));
      await (await countedMail("a@example.org", place)).failed(left);
      const [url, init] = fetcher.mock.calls[0]!;
      expect(url).toBe("http://identity/internal/v1/sign-in-mails/failed");
      expect(init.headers).toMatchObject({ "x-forwarded-for": "203.0.113.7" });
      expect(JSON.parse(init.body as string)).toEqual({ email: "a@example.org", console: place === "console", left });
    }
    person.headers = new Headers();
    const fetcher = identity(status(204));
    await (await countedMail("a@example.org", "website")).failed(true);
    expect(fetcher.mock.calls[0]![1].headers).not.toHaveProperty("x-forwarded-for");

    const log = vi.spyOn(console, "error").mockImplementation(() => {});
    for (const answer of [status(503), away]) {
      identity(answer);
      await expect((await countedMail("a@example.org", "website")).failed(true)).resolves.toBeUndefined();
    }
    expect(log.mock.calls.flat().join(" ").match(/still counts a sign-in link/g)).toHaveLength(2);
    log.mockRestore();
  });
});

describe("withStatus", () => {
  const json = (url: string) => Response.json({ url }, { headers: { location: url, "x-kept": "1" } });

  it("is 429 for a program over the limit", async () => {
    const page = "http://localhost/account?error=TooManyLinks";
    const answer = withStatus(json(page));
    expect(answer.status).toBe(429);
    expect(answer.headers.get("x-kept")).toBe("1");
    await expect(answer.json()).resolves.toEqual({ url: page });
  });

  it("leaves every other answer as it is", () => {
    for (const answer of [
      json("http://localhost/api/auth/verify-request"),
      json("http://localhost/account?error=MailNotSent"),
      new Response(null, { status: 302, headers: { location: "/account?error=TooManyLinks" } }),
      Response.json(null),
    ]) {
      expect(withStatus(answer)).toBe(answer);
    }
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

  it("says when there were too many", async () => {
    const send = async () => "http://localhost/account?error=TooManyLinks";
    await expect(afterMail("/customer", send)).resolves.toBe(
      "/account?callbackUrl=%2Fcustomer&error=TooManyLinks",
    );
    expect(signInMessage("TooManyLinks")).toContain("try again in an hour");
    // Nobody knows here whether one of the mails arrived.
    expect(signInMessage("TooManyLinks")).toContain("If you have a link in a mail, it still works.");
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
