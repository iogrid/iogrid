import "@testing-library/jest-dom/vitest";

import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { toast } from "sonner";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { AskedPanel } from "@/app/asked/panel";
import * as api from "@/lib/api";
import type { ApiClient } from "@/lib/api";

const at = new Date().toISOString();
const get = vi.fn();
const post = vi.fn();
let wishes: object[];
beforeEach(() => {
  vi.spyOn(api, "browserApi").mockReturnValue({ get, post } as unknown as ApiClient);
  vi.spyOn(toast, "error");
  vi.spyOn(toast, "success");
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

it("shows each person once, with all that he asked for", async () => {
  render(<AskedPanel />);
  await screen.findByText("a@example.org");
  expect(group("Wait for an invitation").getAllByRole("listitem")).toHaveLength(1);
  expect(group("Wait for an invitation").getByText(/when the VPN opens, an invitation: his Mac/)).toBeInTheDocument();
  expect(group("Want to hear when something opens").getByText("b@example.org")).toBeInTheDocument();
  expect(group("Are invited").getByText("c@example.org")).toBeInTheDocument();
  expect(group("Are invited").queryByRole("button", { name: /^Invite/ })).toBeNull();
});

it("says of a guest who was taken off the list that he is no newcomer, and which wishes it shows", async () => {
  const before = /may not sign in now: was taken off the list/;
  wishes = [
    { mail: "gone@example.org", what: "invitation", asked_at: at, invited: false, account: true },
    { mail: "new@example.org", what: "invitation", asked_at: at, invited: false, account: false },
    { mail: "guest@example.org", what: "invitation", asked_at: at, invited: true, account: true },
  ];
  get.mockResolvedValue({ wishes, all: 501 });
  render(<AskedPanel />);
  const row = (mail: string) => screen.getByText(mail).closest("li")!;
  await screen.findByText("gone@example.org");
  expect(row("gone@example.org")).toHaveTextContent(before);
  expect(row("new@example.org")).not.toHaveTextContent(before);
  expect(row("guest@example.org")).not.toHaveTextContent(before);
  expect(screen.getByText("Only 3 of 501 wishes are shown, the newest first.")).toBeInTheDocument();
});

it("invites, and says that no mail has left", async () => {
  render(<AskedPanel />);
  fireEvent.click(await screen.findByRole("button", { name: "Invite a@example.org" }));
  await waitFor(() => expect(toast.success).toHaveBeenCalledWith(expect.stringContaining("No mail has left")));
  expect(post.mock.calls).toEqual([["/api/v1/admin/wishes/invite", { mail: "a@example.org" }]]);
  expect(get).toHaveBeenCalledTimes(2);
});

it("deletes only after a yes, and says when that did not work", async () => {
  const yes = vi.spyOn(window, "confirm").mockReturnValue(false);
  render(<AskedPanel />);
  const button = await screen.findByRole("button", { name: "Delete b@example.org" });
  fireEvent.click(button);
  expect(post).not.toHaveBeenCalled();
  yes.mockReturnValue(true);
  post.mockRejectedValueOnce(new Error("not now"));
  fireEvent.click(button);
  await waitFor(() => expect(toast.error).toHaveBeenCalledWith("not now"));
  expect(post.mock.calls).toEqual([["/api/v1/admin/wishes/forget", { mail: "b@example.org" }]]);
});
