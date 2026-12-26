import "@testing-library/jest-dom/vitest";
import { render, screen } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { HasSession } from "@/components/enter-button";
import { Nav } from "@/components/marketing-rich/Nav";
import { landing } from "@/lib/landing";

vi.mock("next/navigation", async (real) => ({ ...(await real<object>()), usePathname: () => "/" }));

beforeEach(() => {
  vi.stubEnv("AUTH_URL", "https://grid.example");
});
afterEach(() => vi.unstubAllEnvs());

it("the home page has the way to the sign-in, and says so when somebody is signed in", () => {
  const { unmount } = render(<Nav />);
  expect(screen.getByRole("link", { name: "Sign in" })).toHaveAttribute("href", "/account?callbackUrl=%2Fhome");
  expect(screen.getByRole("link", { name: "Get started" })).toHaveAttribute("href", "/welcome");
  expect(screen.getByRole("link", { name: "Become a provider" })).toHaveAttribute("href", "/providers");
  unmount();
  render(<HasSession value={true}><Nav /></HasSession>);
  expect(screen.getByRole("link", { name: "Open ioGrid" })).toHaveAttribute("href", "/home");
  for (const name of ["Sign in", "Get started", "Become a provider"]) expect(screen.queryByRole("link", { name })).toBeNull();
});

it.each([
  [undefined, "/home"],
  ["", "/home"],
  ["/", "/home"],
  ["https://grid.example", "/home"],
  ["https://grid.example/?a=1", "/home"],
  ["/balance/earned", "/balance/earned"],
  ["https://grid.example/phone/1", "https://grid.example/phone/1"],
])("a sign-in that wanted %j leads to %j", (wanted, to) => expect(landing(wanted)).toBe(to));
