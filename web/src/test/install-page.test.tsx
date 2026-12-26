import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, describe, expect, it, vi } from "vitest";
import InstallPage from "@/app/install/page";

vi.mock("next/headers", () => ({ headers: async () => new Headers() }));
vi.mock("@/lib/auth", () => ({ auth: async () => null }));

afterEach(() => vi.unstubAllEnvs());

describe("/install", () => {
  it("shows the commands of this installation", () => {
    vi.stubEnv("AUTH_URL", "https://grid.example");
    vi.stubEnv("IOGRID_API_URL", "https://api.grid.example");
    const html = renderToStaticMarkup(<InstallPage />);
    expect(html).toContain("curl -fsSL https://grid.example/install/mac | IOGRID_COORDINATOR_URL=https://api.grid.example ");
    expect(html).not.toContain("https://iogrid.org/install/");
  });

  it("links a file for the Mac only when there is one with Apple's signature", () => {
    expect(renderToStaticMarkup(<InstallPage />)).not.toContain(".pkg");
    vi.stubEnv("IOGRID_MAC_DOWNLOAD_URL", "https://releases.example/latest/iogrid.pkg");
    expect(renderToStaticMarkup(<InstallPage />)).toContain('href="https://releases.example/latest/iogrid.pkg"');
  });

  // installer/install.sh asks this, see ask_about_ios there.
  it("says that an update switches on no iPhone builds, and how to do it", () => {
    const page = document.createElement("div");
    page.innerHTML = renderToStaticMarkup(<InstallPage />);
    const update = [...page.querySelectorAll("section")].find(
      (s) => s.querySelector("h2")?.textContent === "Update a Mac or PC",
    );
    const text = update?.textContent?.replace(/\s+/g, " ") ?? "";
    expect(text).toContain("An update never switches on iPhone builds");
    expect(text).toContain("IOGRID_IOS_RUNNER=tart");
    expect(text).toContain("IOGRID_IOS_RUNNER=off");
  });
});
