import { cleanup, render } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import type { ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { programHasSwitches } from "@/lib/hosts";
import ProvidersPage from "@/app/providers/page";
import ProvideDashboardPage from "@/app/provider/page";
import ProvideSchedulePage from "@/app/provider/schedule/page";
import TermsPage from "@/app/terms/page";

type Shell = { subtitle?: ReactNode; children: ReactNode };
vi.mock("@/components/layout/portal-shell", () => ({
  PortalShell: ({ subtitle, children }: Shell) => (
    <>
      {subtitle}
      {children}
    </>
  ),
}));
vi.mock("@/components/marketing/marketing-shell", () => ({ MarketingShell: ({ children }: Shell) => <>{children}</> }));
vi.mock("@/app/provider/schedule/editor", () => ({ ScheduleEditor: () => null }));
vi.mock("@/app/provider/overview", () => ({
  ProvideOverview: ({ switches }: { switches: boolean }) => <p>the overview: {String(switches)}</p>,
}));

const SETTING = "IOGRID_PROGRAM_HAS_SWITCHES";

afterEach(() => {
  cleanup();
  vi.unstubAllEnvs();
});

it("takes nothing but true for a yes", () => {
  const log = vi.spyOn(console, "error").mockImplementation(() => {});
  expect(programHasSwitches()).toBe(false);
  for (const [value, is] of [["", false], ["false", false], ["true", true], ["TRUE", false], ["0.1.7", false]] as const) {
    vi.stubEnv(SETTING, value);
    expect(programHasSwitches(), value).toBe(is);
  }
  expect(log.mock.calls).toEqual([[`${SETTING} is not used: it is not true or false`]]);
  log.mockRestore();
});

// An owner accepts the text that he reads, and its date is stored.
it.each([["", "2026-12-26"], ["true", "2026-12-27"]])("the terms have one date with the setting %j", (value, date) => {
  vi.stubEnv(SETTING, value);
  const { container } = render(<TermsPage />);
  expect(container).toHaveTextContent(`Last updated ${date}.`);
  expect(container).toHaveTextContent(`Version of ${date}`);
});

// While the installers fetch a program without switches, an owner has to read that customers use
// his connection, and not that they do not.
describe.each<[string, () => ReactNode, string, string]>([
  ["/providers", ProvidersPage, "passes on customers' internet traffic as long as the program runs", "unless you switch that on"],
  ["/provider/schedule", ProvideSchedulePage, "passes on customer traffic as long as the program on it runs", "unless you switch that on"],
  ["/terms", TermsPage, "passes on customer traffic as long as the iogrid program on it runs", "Only what you have switched on yourself"],
  ["/provider", ProvideDashboardPage, "the overview: false", "the overview: true"],
])("%s", (_, page, before, now) => {
  const text = (value: string) => {
    vi.stubEnv(SETTING, value);
    return render(page()).container;
  };

  it("says what is so with the program that the installers fetch", () => {
    const old = text("");
    expect(old).toHaveTextContent(before);
    expect(old).not.toHaveTextContent(/0\.1\.7|switch that on|switched on yourself|not open yet/);
    expect(old).not.toHaveTextContent(now);
  });

  it("says what is new once that program is out", () => {
    const page = text("true");
    expect(page).toHaveTextContent(now);
    expect(page).not.toHaveTextContent(before);
  });
});
