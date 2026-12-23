import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import ComputePage from "@/app/compute/page";
import GpuPage from "@/app/gpu/page";
import PricingPage from "@/app/pricing/page";

// The provider program refuses container and GPU jobs (#864). Until it runs
// them, no public page may offer them at a price.
describe("work that customers cannot order yet", () => {
  it.each([
    ["/compute", ComputePage],
    ["/gpu", GpuPage],
  ])("%s says so, without a price and without a way to order", (_, Page) => {
    render(<Page />);
    const main = screen.getByRole("main");
    expect(main.textContent).toContain("Not available yet.");
    expect(main.textContent).not.toContain("$");
    expect(main.querySelector('a[href="/customer"]')).toBeNull();
  });

  it("has no price on /pricing", () => {
    render(<PricingPage />);
    const main = screen.getByRole("main");
    expect(main.textContent).not.toMatch(/vCPU|GPU-hour|OCI|Docker/);
    expect(screen.getAllByText("Not yet")).toHaveLength(2);
  });
});
