import { expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";

import { TransparencyDemoEmbed } from "@/components/marketing-rich/TransparencyDemoEmbed";

it("the audit box of the home page says that it is an example", () => {
  const { container } = render(<TransparencyDemoEmbed />);
  expect(screen.getByRole("figure")).toHaveTextContent(/^Example\./);
  expect(container).toHaveTextContent("It shows no real traffic.");
  expect(container.textContent).not.toMatch(/live|updated|ago/i);
  expect(container.querySelector(".animate-ping, button")).toBeNull();
});
