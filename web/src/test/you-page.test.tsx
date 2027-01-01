/** /you as somebody sees it who has just signed in for the first time. */
import { cleanup, render, screen, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, expect, it, vi } from "vitest";

import YouPage from "@/app/(mine)/you/page";

vi.mock("@/lib/signed-in", () => ({ signedIn: async () => ({ id: "p", email: "jane.doe@example.org" }) }));
vi.mock("@/lib/use-workspace", () => ({ useWorkspace: () => ({ id: "w", error: null, person: "p", all: [] }), useWorkspaceLink: () => (href: string) => href }));
vi.mock("next/navigation", () => ({ useSearchParams: () => new URLSearchParams(), usePathname: () => "/you", useRouter: () => ({}) }));
vi.mock("next-auth/react", () => ({ signOut: vi.fn() }));
vi.stubGlobal("fetch", async () => new Response("{}", { status: 503 }));
afterEach(cleanup);

it("leads on to what one can do here, and the way out is quiet beside it", async () => {
  render(await YouPage());
  const main = screen.getByRole("main");
  expect(within(main).getByRole("heading", { level: 1, name: "Jane Doe" })).toBeVisible();
  const bright = [...main.querySelectorAll<HTMLElement>(".btn:not(.line)")];
  expect(bright.map((b) => [b.textContent, b.getAttribute("href")])).toEqual([["To Home", "/home"]]);
  expect(within(main).getByRole("button", { name: "Sign out" })).not.toHaveClass("btn");
});

it("says in one sentence which mails always come, and not in a list that looks like a choice", async () => {
  render(await YouPage());
  const mails = screen.getByRole("heading", { name: "When we write to you" }).parentElement!;
  expect(within(mails).getAllByRole("list").map((l) => l.getAttribute("aria-label"))).toEqual(["Mails that you can switch off"]);
  expect(mails).toHaveTextContent("What always comes: the code to sign in, and a word when another way in is joined or when your wallet changes.");
});
