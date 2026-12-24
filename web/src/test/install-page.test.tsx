import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it, vi } from "vitest";
import InstallPage from "@/app/install/page";

vi.mock("next/headers", () => ({ headers: async () => new Headers() }));
vi.mock("@/lib/auth", () => ({ auth: async () => null }));

describe("/install", () => {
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
