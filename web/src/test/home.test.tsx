/** The home page for whoever is signed in: his name, his tokens and the way to more of them. A visitor sees nothing of it. */
import "@testing-library/jest-dom/vitest";
import { act, render, screen, within } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "vitest";

import LandingPage from "@/app/page";
import { ApiError } from "@/lib/api";
import { withHome } from "./home-answer";

const WORKSPACE = "18c9fd5d-0000-4000-8000-000000000001";
const now = vi.hoisted(() => ({
  cookies: [] as { name: string }[],
  auth: vi.fn(),
  workspace: { id: null as string | null, error: null as string | null },
  get: vi.fn(),
}));
vi.mock("next/headers", () => ({ cookies: async () => ({ getAll: () => now.cookies }) }));
vi.mock("@/lib/auth", () => ({ auth: now.auth }));
vi.mock("@/lib/use-workspace", () => ({ useWorkspace: () => ({ ...now.workspace, all: [] }), useWorkspaceLink: () => (href: string) => href }));
vi.mock("next-auth/react", () => ({ signOut: vi.fn() }));
vi.mock("@/lib/api", async (original) => ({ ...(await original<typeof import("@/lib/api")>()), browserApi: () => ({ get: withHome(now.get) }) }));

const books = { available: "249000000000", reserved: "0", frozen: false, price_per_minute: "500000000", low: false, lines: [] };
const show = async () => {
  const shown = render(await LandingPage());
  return { ...shown, account: () => within(screen.getByRole("region", { name: "Your account" })) };
};

beforeEach(() => {
  now.cookies = [{ name: "__Secure-authjs.session-token" }];
  now.auth.mockReset().mockResolvedValue({ user: { name: "Ada Lovelace", email: "ada@example.org" } });
  now.workspace = { id: WORKSPACE, error: null };
  now.get.mockReset().mockImplementation(async (path: string) => {
    if (path.includes("/customer/credit")) throw new ApiError(503, "unavailable", "");
    return books;
  });
});

it("says who is signed in and what he has, and leads to more of it", async () => {
  const { account } = await show();
  expect(account().getByText("Signed in as Ada Lovelace")).toBeVisible();
  expect(account().getByRole("status")).toHaveTextContent("Loading your balance…");
  expect(await account().findByRole("link", { name: "Your wallet: 249 GRID" })).toHaveAttribute("href", "/balance");
  expect(account().getByRole("link", { name: "Buy tokens" })).toHaveAttribute("href", "/balance/buy");
});

it("has the address of whoever has given no name", async () => {
  now.auth.mockResolvedValue({ user: { name: null, email: "ada@example.org" } });
  const { account } = await show();
  expect(account().getByText("Signed in as ada@example.org")).toBeVisible();
  await account().findByText("249 GRID");
});

it("shows no number that it does not know", async () => {
  now.get.mockRejectedValue(new ApiError(503, "unavailable", ""));
  const { account, unmount } = await show();
  expect(await account().findByText("Your balance cannot be read right now. Your tokens are not lost.")).toBeVisible();
  unmount();
  now.workspace = { id: null, error: "HTTP 503" };
  const other = await show();
  expect(other.account().getByRole("status")).toHaveTextContent("Your balance cannot be read right now.");
  expect(other.account().getByRole("link", { name: "Buy tokens" })).toHaveAttribute("href", "/balance/buy");
  expect(screen.getByRole("region", { name: "Your account" })).not.toHaveTextContent("GRID");
});

it("does not leave an old number there as if it were today's", async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  const { account } = await show();
  await account().findByText("249 GRID");
  now.get.mockRejectedValue(new ApiError(503, "unavailable", ""));
  await act(() => vi.advanceTimersByTimeAsync(20_000));
  expect(account().getByRole("status")).toHaveTextContent("Your balance cannot be read right now. Your tokens are not lost.");
  expect(account().queryByText(/GRID/)).toBeNull();
  vi.useRealTimers();
});

it("shows nothing of it to a visitor, or when the session has ended", async () => {
  now.auth.mockResolvedValue(null);
  const { unmount } = await show();
  expect(screen.queryByRole("region", { name: "Your account" })).toBeNull();
  unmount();
  now.cookies = [];
  now.auth.mockClear();
  await show();
  expect(screen.queryByRole("region", { name: "Your account" })).toBeNull();
  expect(now.auth, "a visitor costs no question").not.toHaveBeenCalled();
  expect(now.get).not.toHaveBeenCalled();
});
