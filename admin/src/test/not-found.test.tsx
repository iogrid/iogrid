import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import nextConfig from "../../next.config";
import NotFound from "@/app/not-found";

describe("an address that leads nowhere", () => {
  it("shows the way to the first page", () => {
    render(<NotFound />);
    expect(screen.getByRole("heading", { name: "This page is not here." })).toBeTruthy();
    expect(screen.getByRole("link", { name: "To the first page" }).getAttribute("href")).toBe("/");
  });

  it("is not /home, the first page of the website: it leads to the first page here", async () => {
    const all = await nextConfig.redirects!();
    expect(all).toContainEqual({ source: "/home", destination: "/", permanent: false });
  });
});
