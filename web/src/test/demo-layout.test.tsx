// @vitest-environment node
/** The frame around all pages, on the public website: /demo has less in it. */
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import RootLayout from "@/app/layout";

let nonce: string | undefined;
vi.mock("next/headers", () => ({ cookies: async () => ({ getAll: () => [] }), headers: () => Promise.resolve(new Headers(nonce ? { "x-nonce": nonce } : {})) }));
vi.mock("next/font/local", () => ({ default: () => ({ variable: "font" }) }));
vi.mock("@/components/site-providers", () => ({ SiteProviders: () => "wallet and toasts" }));

describe("the frame of the public website", () => {
  beforeEach(() => vi.stubEnv("AUTH_URL", "https://iogrid.org"));
  afterEach(() => vi.unstubAllEnvs());
  const page = async () => renderToStaticMarkup(await RootLayout({ children: "the page" }));

  it("counts visits, and has the wallet", async () => {
    nonce = undefined;
    const html = await page();
    expect(html).toContain("wallet and toasts");
    const script = /<script[^>]*_m\/script\.js[^>]*>/.exec(html)![0];
    // A secret can stand in either: a sign-in in the first, a link that has lost its /b in the second.
    expect(script).toContain('data-exclude-search="true"');
    expect(script).toContain('data-exclude-hash="true"');
  });

  // Its policy would refuse the script. It is not to be asked for at all.
  it("has none of that around a demo", async () => {
    nonce = "n";
    const html = await page();
    expect(html).toContain("the page");
    expect(html).not.toMatch(/_m\/|ld\+json|wallet and toasts/);
  });
});
