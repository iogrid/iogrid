// @vitest-environment node
import { describe, expect, it } from "vitest";

import { linkPage, mayUseLink } from "@/lib/open-link";

const LINK = "https://site.example/api/auth/callback/nodemailer?callbackUrl=https%3A%2F%2Fsite.example%2F&token=secret&email=";
const page = async (email: string) => {
  const answer = linkPage(new URL(LINK + encodeURIComponent(email)));
  return { headers: answer.headers, status: answer.status, body: await answer.text() };
};

describe("a sign-in link", () => {
  it.each([
    ["GET", undefined, false],
    ["GET", "same-origin", false],
    ["HEAD", undefined, false],
    ["POST", undefined, true], // a program
    ["POST", "none", true],
    ["POST", "same-origin", true],
    ["POST", "same-site", false],
    ["POST", "cross-site", false],
  ])("%s from %s uses it up: %s", (method, from, uses) => {
    const headers: Record<string, string> = from ? { "sec-fetch-site": from } : {};
    expect(mayUseLink(new Request(LINK, { method, headers }))).toBe(uses);
  });

  it.each([
    ["https://site.example", undefined, true],
    ["http://site.example", undefined, true],
    ["https://other.example", undefined, false],
    ["https://site.example.other.example", undefined, false],
    ["https://site.example:8443", undefined, false],
    ["null", undefined, false], // a page that hides where it is
    ["https://site.example", "cross-site", false],
    ["https://other.example", "same-origin", true], // a browser that says both knows better
  ])("a button of %s in a browser from before 2023 (%s) uses it up: %s", (origin, from, uses) => {
    const headers: Record<string, string> = { origin, host: "site.example", ...(from ? { "sec-fetch-site": from } : {}) };
    expect(mayUseLink(new Request(LINK, { method: "POST", headers }))).toBe(uses);
  });

  it("shows a page that names the person, posts to its own address and keeps the link to itself", async () => {
    const { headers, status, body } = await page("ann@example.org");
    expect(status).toBe(200);
    expect(body).toContain("You sign in as <strong>ann@example.org</strong> on this device.");
    expect(body).toContain('<form method="post"><button type="submit">Sign in</button></form>');
    expect(body).not.toMatch(/secret|src=|href=|url\(/);
    expect(headers.get("cache-control")).toBe("no-store");
    expect(headers.get("referrer-policy")).toBe("strict-origin");
    const policy = headers.get("content-security-policy")!;
    const nonce = /script-src 'nonce-([^']{24})'/.exec(policy)![1]!;
    expect(policy.replaceAll(nonce, "N")).toBe(
      "default-src 'none'; style-src 'nonce-N'; script-src 'nonce-N'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'",
    );
    expect(body.split(`nonce="${nonce}"`)).toHaveLength(3);
    expect((await page("ann@example.org")).body).not.toContain(nonce);
  });

  it("names the one of two addresses with which NextAuth signs in", async () => {
    const two = new URL(`${LINK}ann%40example.org&email=eve%40example.org`);
    expect(Object.fromEntries(two.searchParams).email).toBe("eve@example.org"); // as NextAuth reads it
    const body = await linkPage(two).text();
    expect(body).toContain("<strong>eve@example.org</strong>");
    expect(body).not.toContain("ann@example.org");
  });

  it("writes nothing of a stranger into the page", async () => {
    for (const odd of ['<script>alert(1)</script>@example.org', "Your account is locked. Call 555", "", "a@b\u202e.example"]) {
      expect((await page(odd)).body, odd).toContain("<p>You sign in on this device.</p>");
    }
    expect((await page("a&b'c@example.org")).body).toContain("<strong>a&#38;b&#39;c@example.org</strong>");
  });
});
