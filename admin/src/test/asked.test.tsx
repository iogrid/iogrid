import "@testing-library/jest-dom/vitest";

import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { toast } from "sonner";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { AskedPanel } from "@/components/asked/asked";
import * as api from "@/lib/api";
import type { ApiClient } from "@/lib/api";

// A press that comes at once is taken: nobody waits a second here (lib/use-settled.ts).
vi.mock("@/lib/use-settled", () => ({ useSettled: () => true }));

const at = new Date().toISOString();
const get = vi.fn();
const post = vi.fn();
let wishes: object[];
beforeEach(() => {
  vi.spyOn(api, "browserApi").mockReturnValue({ get, post } as unknown as ApiClient);
  vi.spyOn(toast, "error");
  wishes = [
    { mail: "a@example.org", what: "vpn", asked_at: at, invited: false },
    { mail: "a@example.org", what: "invitation", wants: "mac", asked_at: at, invited: false },
    { mail: "b@example.org", what: "gpu", asked_at: at, invited: false },
    { mail: "c@example.org", what: "invitation", wants: "both", asked_at: at, invited: true },
  ];
  get.mockImplementation(async () => ({ wishes, all: wishes.length }));
  post.mockResolvedValue(undefined);
});
afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  get.mockReset();
  post.mockReset();
});

const group = (name: string) => within(screen.getByRole("region", { name }));

it("shows each person once, with all that was asked for", async () => {
  render(<AskedPanel />);
  await screen.findByRole("link", { name: "a@example.org" });
  expect(group("They ask to come in").getAllByRole("listitem")).toHaveLength(1);
  expect(group("They ask to come in").getByText(/when the VPN opens, to share a computer/)).toBeInTheDocument();
  expect(group("Want to hear when something opens").getByRole("link", { name: "b@example.org" })).toBeInTheDocument();
  expect(group("Are invited").getByRole("link", { name: "c@example.org" })).toBeInTheDocument();
  expect(group("Are invited").queryByRole("button", { name: /^Invite/ })).toBeNull();
});

it("has who is invited and asks for the app apart, until the wish is deleted", async () => {
  wishes.push({ mail: "d@example.org", what: "invitation", wants: "vpn", asked_at: at, invited: true, account: true });
  wishes.push({ mail: "e@example.org", what: "invitation", wants: "vpn", asked_at: at, invited: false });
  render(<AskedPanel />);
  await screen.findByRole("link", { name: "d@example.org" });
  const app = group("Ask for the app on the iPhone");
  expect(app.getAllByRole("listitem")).toHaveLength(1);
  expect(app.getByText(/^Wants the VPN\./)).toBeInTheDocument();
  expect(app.getByText(/Invite them to the app at Apple, then delete the wish here/)).toBeInTheDocument();
  expect(group("Are invited").queryByRole("link", { name: "d@example.org" })).toBeNull();
  // Who is not invited asks to come in first.
  expect(group("They ask to come in").getByRole("link", { name: "e@example.org" })).toBeInTheDocument();
  fireEvent.click(app.getByRole("button", { name: "Delete d@example.org" }));
  fireEvent.click(screen.getByRole("button", { name: "Delete it" }));
  await waitFor(() => expect(post.mock.calls).toEqual([["/api/v1/admin/wishes/forget", { mail: "d@example.org" }]]));
});

it("says of a guest who was taken off the list that this is no newcomer, and which wishes it shows", async () => {
  const before = /may not sign in now: was taken off the list/;
  wishes = [
    { mail: "gone@example.org", what: "invitation", asked_at: at, invited: false, account: true },
    { mail: "new@example.org", what: "invitation", asked_at: at, invited: false, account: false },
    { mail: "guest@example.org", what: "invitation", asked_at: at, invited: true, account: true },
  ];
  get.mockResolvedValue({ wishes, all: 501 });
  render(<AskedPanel />);
  const row = (mail: string) => screen.getByRole("link", { name: mail }).closest("li")!;
  await screen.findByRole("link", { name: "gone@example.org" });
  expect(row("gone@example.org")).toHaveTextContent(before);
  expect(row("new@example.org")).not.toHaveTextContent(before);
  expect(row("guest@example.org")).not.toHaveTextContent(before);
  expect(screen.getByText("Only 3 of 501 wishes are shown, the newest first.")).toBeInTheDocument();
});

it("invites, and says so when a mail tells the person", async () => {
  post.mockResolvedValueOnce({ mailed: true });
  render(<AskedPanel />);
  fireEvent.click(await screen.findByRole("button", { name: "Invite a@example.org" }));
  await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent(/^a@example.org Can sign in now. A mail tells them.$/));
});

it("invites, and says that no mail has left", async () => {
  render(<AskedPanel />);
  fireEvent.click(await screen.findByRole("button", { name: "Invite a@example.org" }));
  await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent("a@example.org Can sign in now. No mail has left. Write to them"));
  expect(post.mock.calls).toEqual([["/api/v1/admin/wishes/invite", { mail: "a@example.org" }]]);
  expect(get).toHaveBeenCalledTimes(2);
});

it("deletes only after a yes, and says when that did not work", async () => {
  render(<AskedPanel />);
  const button = await screen.findByRole("button", { name: "Delete b@example.org" });
  fireEvent.click(button);
  fireEvent.click(screen.getByRole("button", { name: "Keep it" }));
  expect(post).not.toHaveBeenCalled();
  post.mockRejectedValueOnce(new Error("not now"));
  fireEvent.click(button);
  fireEvent.click(screen.getByRole("button", { name: "Delete it" }));
  await waitFor(() => expect(toast.error).toHaveBeenCalledWith("not now"));
  expect(post.mock.calls).toEqual([["/api/v1/admin/wishes/forget", { mail: "b@example.org" }]]);
});
