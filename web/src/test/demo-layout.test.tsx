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

  it("counts visits while the service for that runs, and has the wallet", async () => {
    nonce = undefined;
    vi.stubEnv("IOGRID_COUNTS_VISITS", "on");
    const html = await page();
    expect(html).toContain("wallet and toasts");
    const script = /<script[^>]*_m\/script\.js[^>]*>/.exec(html)![0];
    // A secret can stand in either: a sign-in in the first, a link that has lost its /b in the second.
    expect(script).toContain('data-exclude-search="true"');
    expect(script).toContain('data-exclude-hash="true"');
  });

  // Without the service the browser would write two errors into its console on every page.
  it("asks for no file that nobody gives", async () => {
    nonce = undefined;
    for (const value of ["", "off"]) {
      vi.stubEnv("IOGRID_COUNTS_VISITS", value);
      const html = await page();
      expect(html, value).toContain("wallet and toasts");
      expect(html, value).not.toContain("_m/");
    }
  });

  it("counts nobody on an installation that is not iogrid.org", async () => {
    nonce = undefined;
    vi.stubEnv("IOGRID_COUNTS_VISITS", "on");
    vi.stubEnv("AUTH_URL", "https://grid.example.org");
    expect(await page()).not.toContain("_m/");
  });

  // Its policy would refuse the script. It is not to be asked for at all.
  it("has none of that around a demo", async () => {
    nonce = "n";
    vi.stubEnv("IOGRID_COUNTS_VISITS", "on");
    const html = await page();
    expect(html).toContain("the page");
    expect(html).not.toMatch(/_m\/|ld\+json|wallet and toasts/);
  });
});
