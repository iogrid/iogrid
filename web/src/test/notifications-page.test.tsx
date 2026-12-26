import { expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";

vi.mock("@/components/layout/portal-shell", () => ({
  PortalShell: ({ subtitle, children }: { subtitle: string; children: React.ReactNode }) => (
    <main>
      <p>{subtitle}</p>
      {children}
    </main>
  ),
}));

import AccountNotificationsPage from "@/app/account/notifications/page";

it("promises no mail that does not leave, and offers no choice that nothing reads", () => {
  render(<AccountNotificationsPage />);
  const none = screen.getByRole("heading", { name: "You get no mail" }).parentElement!;
  expect(none).toHaveTextContent(/about your earnings, a change of your wallet, or news/);
  expect(screen.getByRole("link", { name: "Earnings" })).toHaveAttribute("href", "/provider/earnings");
  expect(screen.queryAllByRole("checkbox")).toHaveLength(0);
});
