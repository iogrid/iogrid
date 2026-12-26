import "@testing-library/jest-dom/vitest";
import { render, screen } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { EnterWord, HasSession } from "@/components/enter-button";
import { landing } from "@/lib/landing";

vi.mock("next/navigation", async (real) => ({ ...(await real<object>()), usePathname: () => "/" }));

beforeEach(() => {
  vi.stubEnv("AUTH_URL", "https://grid.example");
});
afterEach(() => vi.unstubAllEnvs());

it("a public page has the way to the sign-in, and further in for whoever is signed in", () => {
  const { unmount } = render(<EnterWord />);
  expect(screen.getByRole("link", { name: "Sign in" })).toHaveAttribute("href", "/in");
  unmount();
  render(<HasSession value={true}><EnterWord /></HasSession>);
  expect(screen.getByRole("link", { name: "Open ioGrid" })).toHaveAttribute("href", "/home");
  expect(screen.queryByRole("link", { name: "Sign in" })).toBeNull();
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
