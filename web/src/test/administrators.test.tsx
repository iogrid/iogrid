/** The way to the administrator view: whoever runs ioGrid sees it on every page, and nobody else. */
import "@testing-library/jest-dom/vitest";
import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";

import { TopLine } from "@/design";
import { adminFor } from "@/lib/administrators";

afterEach(() => {
  cleanup();
  vi.unstubAllEnvs();
});

it("is for the addresses of the list only", () => {
  vi.stubEnv("IOGRID_ADMIN_URL", "https://admin.example.org");
  vi.stubEnv("IOGRID_ADMIN_EMAILS", "ann@example.org, Bob@Example.org");
  expect(adminFor("ann@example.org")).toBe("https://admin.example.org");
  expect(adminFor("BOB@example.org")).toBe("https://admin.example.org");
  for (const other of ["eve@example.org", "ann@example.org.evil.test", "", null, undefined]) expect(adminFor(other)).toBeUndefined();
});

it("is nowhere without a list or an address", () => {
  vi.stubEnv("IOGRID_ADMIN_URL", "");
  vi.stubEnv("IOGRID_ADMIN_EMAILS", "ann@example.org");
  expect(adminFor("ann@example.org")).toBeUndefined();
  vi.stubEnv("IOGRID_ADMIN_URL", "https://admin.example.org");
  vi.stubEnv("IOGRID_ADMIN_EMAILS", "");
  expect(adminFor("ann@example.org")).toBeUndefined();
});

it("stands in the top line, on a phone too", () => {
  render(<TopLine me="Ann" admin="https://admin.example.org" />);
  const way = screen.getByRole("link", { name: "Administration" });
  expect(way).toHaveAttribute("href", "https://admin.example.org");
  expect(way).not.toHaveClass("hide-m");
  cleanup();
  render(<TopLine me="Eve" />);
  expect(screen.queryByRole("link", { name: "Administration" })).toBeNull();
});
