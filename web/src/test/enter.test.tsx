import "@testing-library/jest-dom/vitest";
import { render, screen } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import StartPage from "@/app/start/page";
import { HasSession } from "@/components/enter-button";
import { RememberSide } from "@/components/layout/remember-side";
import { Nav } from "@/components/marketing-rich/Nav";
import { landing } from "@/lib/landing";

const jar = vi.hoisted(() => ({ path: "/provider", side: undefined as string | undefined, user: { email: "ann@example.org" } as object | undefined }));
vi.mock("@/lib/auth", () => ({ auth: async () => (jar.user ? { user: jar.user } : null) }));
vi.mock("next/headers", () => ({ cookies: async () => ({ get: () => (jar.side ? { value: jar.side } : undefined) }) }));
vi.mock("next/navigation", async (real) => ({
  ...(await real<object>()),
  usePathname: () => jar.path,
  redirect: (to: string) => {
    throw new Error(to); // as the real one, it does not come back
  },
}));

beforeEach(() => {
  vi.stubEnv("AUTH_URL", "https://grid.example");
  jar.side = undefined;
  jar.user = { email: "ann@example.org" };
});
afterEach(() => vi.unstubAllEnvs());

it("the home page has the way to the sign-in, and says so when somebody is signed in", () => {
  const { unmount } = render(<Nav />);
  expect(screen.getByRole("link", { name: "Sign in" })).toHaveAttribute("href", "/start");
  expect(screen.getByRole("link", { name: "Get started" })).toHaveAttribute("href", "/welcome");
  expect(screen.getByRole("link", { name: "Become a provider" })).toHaveAttribute("href", "/providers");
  unmount();
  render(<HasSession value={true}><Nav /></HasSession>);
  expect(screen.getByRole("link", { name: "Open ioGrid" })).toHaveAttribute("href", "/start");
  for (const name of ["Sign in", "Get started", "Become a provider"]) expect(screen.queryByRole("link", { name })).toBeNull();
});

it.each([
  [undefined, "/start"],
  ["", "/start"],
  ["/", "/start"],
  ["https://grid.example", "/start"],
  ["https://grid.example/?a=1", "/start"],
  ["/provider/earnings", "/provider/earnings"],
  ["https://grid.example/phone/1", "https://grid.example/phone/1"],
])("a sign-in that wanted %j leads to %j", (wanted, to) => expect(landing(wanted)).toBe(to));

it.each([
  ["customer", "/customer"],
  ["provider", "/provider"],
  [undefined, "/welcome"],
  ["https://other.example", "/welcome"],
  ["constructor", "/welcome"],
])("the last side was %j: /start leads to %s", async (side, to) => {
  jar.side = side;
  await expect(StartPage()).rejects.toThrow(new Error(to));
});

it("/start leads to the sign-in and back", async () => {
  jar.user = undefined;
  jar.side = "provider";
  await expect(StartPage()).rejects.toThrow(new Error("/account?callbackUrl=%2Fstart"));
});

it("remembers the side", () => {
  render(<RememberSide side="provider" />);
  expect(document.cookie).toContain("iogrid-side=provider");
});

it("the wallet is no side: an owner who looks at his balance stays where he was", () => {
  jar.path = "/customer/billing";
  const { rerender } = render(<RememberSide side="customer" />);
  expect(document.cookie).toContain("iogrid-side=provider");
  jar.path = "/customer/phones";
  rerender(<RememberSide side="customer" />);
  expect(document.cookie).toContain("iogrid-side=customer");
});
