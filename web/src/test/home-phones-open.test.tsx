/** The line of the phones on Home says what the page behind it opens for this account. */
import { act, cleanup, render, screen, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { Home } from "@/components/home/home";
import { Frame } from "@/components/layout/frame";
import * as api from "@/lib/api";
import { ApiError, type ApiClient } from "@/lib/api";
import { withHome } from "./home-answer";

vi.mock("@/lib/use-workspace", () => ({
  useWorkspace: () => ({ id: "22222222-2222-4222-8222-222222222222", error: null, person: "11111111-1111-4111-8111-111111111111", all: [] }),
  useChosenWorkspace: () => "",
  useWorkspaceLink: () => (href: string) => href,
}));
vi.mock("next/navigation", () => ({ useSearchParams: () => new URLSearchParams(), usePathname: () => "/home", useRouter: () => ({}) }));
vi.mock("next-auth/react", () => ({ signOut: vi.fn() }));

const ANY = "An iPhone or Android in my browser";
const ANDROID = "An Android in my browser, an iPhone later";

beforeEach(() => void vi.useFakeTimers({ shouldAdvanceTime: true }));
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.restoreAllMocks();
});

it.each([
  ["both kinds", ["android", "ios"], ANY],
  ["iPhones only", ["ios"], ANY],
  ["Android only", ["android"], ANDROID],
  ["none", [], ANY],
  ["nobody knows", undefined, ANY],
])("says it for an account with %s", async (_, platforms, line) => {
  const get = async (path: string) => {
    if (platforms && path.startsWith("/api/v1/customer/phones")) return { phones: [], platforms };
    throw new ApiError(503, "unavailable", "");
  };
  vi.spyOn(api, "browserApi").mockReturnValue({ get: withHome(get) } as unknown as ApiClient);
  render(
    <Frame me="Sam">
      <Home tellMe={vi.fn()} />
    </Frame>,
  );
  await act(() => vi.advanceTimersByTimeAsync(0));
  await act(() => vi.advanceTimersByTimeAsync(0));
  const services = screen.getByRole("list", { name: "The five services" });
  expect(within(services).getByRole("link", { name: new RegExp(`^Phones\\s*${line}$`) })).toBeVisible();
});
