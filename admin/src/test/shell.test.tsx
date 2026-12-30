/** The line at the top of every page: the three places, who is signed in, and the way out. */
import "@testing-library/jest-dom/vitest";

import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";

import { Shell } from "@/components/layout/shell";

const auth = vi.hoisted(() => ({ auth: vi.fn(), signOut: vi.fn() }));
vi.mock("@/lib/auth", () => auth);
afterEach(cleanup);

it("names the three places and says where one is, and has the rest in the foot", async () => {
  auth.auth.mockResolvedValue({ user: { email: "sam@example.com" } });
  render(await Shell({ here: "people", children: <h1>Somebody</h1> }));
  const places = within(screen.getByRole("navigation", { name: "Main" }));
  expect(places.getByRole("link", { name: "Today" })).toHaveAttribute("href", "/");
  expect(places.getByRole("link", { name: "Today" })).not.toHaveAttribute("aria-current");
  expect(places.getByRole("link", { name: "Network" })).toHaveAttribute("href", "/network");
  expect(places.getByRole("link", { name: "People" })).toHaveAttribute("aria-current", "page");
  const foot = within(screen.getByRole("contentinfo"));
  expect(foot.getAllByRole("link").map((a) => a.getAttribute("href"))).toEqual(["/versions", "/abuse"]);
  expect(screen.getByRole("link", { name: "Skip to the page" })).toHaveAttribute("href", "#page");
});

it("has the way out behind the initial, and Escape closes it again", async () => {
  auth.auth.mockResolvedValue({ user: { email: "sam@example.com" } });
  render(await Shell({ children: null }));
  const mine = screen.getByLabelText("You, sam@example.com");
  expect(mine).toHaveTextContent("S");
  const box = mine.closest("details")!;
  box.setAttribute("open", "");
  expect(within(box).getByRole("button", { name: "Sign out" })).toHaveAttribute("type", "submit");
  fireEvent.keyDown(within(box).getByRole("button", { name: "Sign out" }), { key: "Escape" });
  expect(box).not.toHaveAttribute("open");
  expect(mine).toHaveFocus();
});
