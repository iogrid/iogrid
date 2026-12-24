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

  // installer/install.sh asks this, see ask_about_ios there.
  it("says that the update asks a Mac that built without isolation", () => {
    const page = document.createElement("div");
    page.innerHTML = renderToStaticMarkup(<InstallPage />);
    const update = [...page.querySelectorAll("section")].find(
      (s) => s.querySelector("h2")?.textContent === "Update a machine",
    );
    const text = update?.textContent?.replace(/\s+/g, " ") ?? "";
    expect(text).toContain("the update stops and asks");
    expect(text).toContain("IOGRID_IOS_RUNNER=native");
    expect(text).toContain("IOGRID_IOS_RUNNER=auto");
  });
});
