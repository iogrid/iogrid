import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, describe, expect, it, vi } from "vitest";
import InstallPage from "@/app/install/page";

const now = vi.hoisted(() => ({ cookies: [] as { name: string }[], user: null as object | null }));
vi.mock("next/headers", () => ({ headers: async () => new Headers(), cookies: async () => ({ getAll: () => now.cookies }) }));
vi.mock("@/lib/auth", () => ({ auth: async () => now.user && { user: now.user } }));
vi.mock("next/navigation", async (real) => ({
  ...(await real<object>()),
  redirect: (to: string) => {
    throw new Error(`to ${to}`);
  },
}));

const page = async (asked: { files?: string } = {}) => renderToStaticMarkup(await InstallPage({ searchParams: Promise.resolve(asked) }));

afterEach(() => {
  vi.unstubAllEnvs();
  now.cookies = [];
  now.user = null;
});

describe("/install", () => {
  it("leads whoever is signed in to the line itself, but for the files; a session that is over is none", async () => {
    now.cookies = [{ name: "authjs.session-token" }];
    expect(await page()).toContain("Sign in and get the line");
    now.user = { email: "ann@example.org" };
    await expect(page()).rejects.toThrow("to /macs/new/get");
    expect(await page({ files: "" })).toContain("iogrid-linux-amd64.deb");
  });

  it("shows the commands of this installation", async () => {
    vi.stubEnv("AUTH_URL", "https://grid.example");
    vi.stubEnv("IOGRID_API_URL", "https://api.grid.example");
    const html = await page();
    expect(html).toContain("curl -fsSL https://grid.example/install/mac | IOGRID_COORDINATOR_URL=https://api.grid.example ");
    expect(html).not.toContain("https://iogrid.org/install/");
  });

  it("links a file for the Mac only when there is one with Apple's signature", async () => {
    expect(await page()).not.toContain(".pkg");
    vi.stubEnv("IOGRID_MAC_DOWNLOAD_URL", "https://releases.example/latest/iogrid.pkg");
    expect(await page()).toContain('href="https://releases.example/latest/iogrid.pkg"');
  });

  // installer/install.sh asks this, see ask_about_ios there.
  it("says that an update switches on no iPhone builds, and how to do it", async () => {
    const all = document.createElement("div");
    all.innerHTML = await page();
    const update = [...all.querySelectorAll("section")].find(
      (s) => s.querySelector("h2")?.textContent === "Update a Mac or PC",
    );
    const text = update?.textContent?.replace(/\s+/g, " ") ?? "";
    expect(text).toContain("An update never switches on iPhone builds");
    expect(text).toContain("IOGRID_IOS_RUNNER=tart");
    expect(text).toContain("IOGRID_IOS_RUNNER=off");
  });
});
