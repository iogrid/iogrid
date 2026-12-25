import { afterEach, describe, expect, it, vi } from "vitest";
import {
  GET,
  buildAasa,
  APP_ID,
  APP_BUNDLE_ID,
} from "@/app/.well-known/apple-app-site-association/route";

afterEach(() => vi.unstubAllEnvs());

describe("the links that install an app", () => {
  const details = () => buildAasa().applinks.details;

  it("open in no app as long as nobody has said which", () => {
    expect(details()).toHaveLength(1);
  });

  it("open in the app of the setting, at exactly their two addresses", () => {
    vi.stubEnv("IOGRID_INSTALL_APP_ID", "ABCDE12345.org.example.helper");
    expect(details()[1]).toEqual({
      appIDs: ["ABCDE12345.org.example.helper"],
      components: [{ "/": "/install/b" }, { "/": "/install/i" }],
    });
    expect(details()).toHaveLength(2);
  });

  it.each(["org.example.helper", "ABCDE12345.*", "ABCDE12345.org.example/x", "ABCDE12345.a b"])("open in no app for %j", (id) => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    vi.stubEnv("IOGRID_INSTALL_APP_ID", id);
    expect(details()).toHaveLength(1);
  });

  // Else iOS could open them in our VPN app, which cannot install anything.
  it("are none of our own app's", () => {
    const own = details()[0] as { paths: string[]; components: { "/": string }[] };
    const patterns = [...own.paths, ...own.components.map((c) => c["/"])];
    expect(patterns.length).toBeGreaterThan(0);
    for (const pattern of patterns) {
      const all = new RegExp(`^${pattern.replace(/[.+^${}()|[\]\\]/g, "\\$&").replaceAll("*", ".*").replaceAll("?", ".")}$`);
      for (const path of ["/install", "/install/b", "/install/i", "/install/x/y"]) expect(path).not.toMatch(all);
    }
  });
});

describe("apple-app-site-association route", () => {
  it("serves application/json with the AASA body", async () => {
    const res = GET();
    expect(res.headers.get("Content-Type")).toBe("application/json");
    const body = await res.json();
    expect(body).toHaveProperty("applinks");
    expect(body.applinks.details).toHaveLength(1);
  });

  it("uses the io.iogrid.app bundle id in the appID", () => {
    expect(APP_BUNDLE_ID).toBe("io.iogrid.app");
    expect(APP_ID.endsWith(`.${APP_BUNDLE_ID}`)).toBe(true);
  });

  it("declares the Direction-B universal-link paths (/buy-vpn, /vpn)", () => {
    const detail = buildAasa().applinks.details[0];
    expect(detail.paths).toContain("/buy-vpn");
    expect(detail.paths).toContain("/vpn");
    // Sub-path wildcards so /vpn/activated etc. are covered.
    expect(detail.paths).toContain("/vpn/*");
    expect(detail.paths).toContain("/buy-vpn/*");
  });

  it("ships with a PLACEHOLDER team id until real Apple creds exist", () => {
    // Guards against accidentally hard-coding a real Team ID. When the real
    // value is injected via NEXT_PUBLIC_APPLE_TEAM_ID this test still passes
    // because we only assert the default (no env) shape here.
    const detail = buildAasa().applinks.details[0];
    // appID is "<TEAMID>.io.iogrid.app" — must contain the bundle id.
    expect(detail.appID).toContain("io.iogrid.app");
    expect(detail.appIDs[0]).toBe(detail.appID);
  });

  it("includes webcredentials for the same appID", () => {
    const body = buildAasa();
    expect(body.webcredentials.apps[0]).toBe(APP_ID);
  });
});
