/**
 * "How I sign in" on /you (#801).
 *
 * #801: the list was empty although GET /api/v1/me had a confirmed address in it, because the answer was
 * spelled differently from what the page read. Both spellings are read; and an answer that does not come
 * is never shown as an empty list.
 *
 * What may be removed follows the server: never the only way in. A wallet of earlier is no way in.
 */
import { describe, expect, it, vi, beforeEach } from "vitest";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";

import { WaysIn } from "@/components/you/ways-in";
import { ApiError } from "@/lib/api";

import { settles } from "./settles";

const apiGet = vi.fn();
const apiDel = vi.fn();
vi.mock("@/lib/api", async (actual) => ({
  ...(await actual<typeof import("@/lib/api")>()),
  browserApi: () => ({ get: apiGet, del: apiDel }),
}));

const USER_ID = "aaaaaaaa-0000-4000-8000-00000000000a";
const MAIL = {
  id: { value: "bbbbbbbb-0000-4000-8000-00000000000b" },
  userId: { value: USER_ID },
  kind: "IDENTIFIER_KIND_MAGIC_LINK",
  verifiedEmail: "jane.doe@example.org",
  subject: "",
};
const GOOGLE = {
  id: { value: "cccccccc-0000-4000-8000-00000000000c" },
  kind: "IDENTIFIER_KIND_GOOGLE",
  verifiedEmail: "jane.doe@example.org",
  subject: "1234567890",
};
const WALLET = {
  id: { value: "dddddddd-0000-4000-8000-00000000000d" },
  kind: "IDENTIFIER_KIND_SOLANA",
  subject: "HN7cABqLq46Es1jh92dQQisAq662SmxELLLsHHe4YWrH",
};
const answers = (...identifiers: object[]) =>
  apiGet.mockResolvedValue({ user: { id: { value: USER_ID }, primaryEmail: "jane.doe@example.org" }, identifiers });

/** A sheet answers no press in its first second. */
async function press(name: string) {
  await settles(screen.getByRole("button", { name }));
  await act(async () => void fireEvent.click(screen.getByRole("button", { name })));
}

describe("WaysIn", () => {
  beforeEach(() => {
    apiGet.mockReset();
    apiDel.mockReset();
  });

  it("shows the confirmed address (#801), and does not offer to remove the only way in", async () => {
    answers(MAIL);
    render(<WaysIn />);
    expect(await screen.findByText("jane.doe@example.org")).toBeInTheDocument();
    expect(screen.getByText("A code or a link by mail")).toBeInTheDocument();
    expect(screen.getByText("Your only way in")).toBeInTheDocument();
    expect(screen.queryByText(/Not confirmed yet/)).not.toBeInTheDocument();
    expect(screen.queryByTestId("remove-identifier")).not.toBeInTheDocument();
  });

  it("reads the older spelling as well", async () => {
    answers({ id: MAIL.id, user_id: { value: USER_ID }, kind: 2, verified_email: "legacy@iogrid.org" });
    render(<WaysIn />);
    expect(await screen.findByText("legacy@iogrid.org")).toBeInTheDocument();
    expect(screen.getByText("A code or a link by mail")).toBeInTheDocument();
  });

  it("removes one of two after a second question that says what is different then", async () => {
    answers(MAIL, GOOGLE);
    apiDel.mockResolvedValueOnce({});
    render(<WaysIn />);
    expect(await screen.findAllByTestId("remove-identifier")).toHaveLength(2);
    fireEvent.click(screen.getByRole("button", { name: "Remove Google, jane.doe@example.org" }));
    expect(screen.getByRole("heading", { name: "Remove Google?" })).toBeInTheDocument();
    expect(
      screen.getByText("Google then never opens this account again. A code to jane.doe@example.org still does."),
    ).toBeInTheDocument();
    expect(apiDel).not.toHaveBeenCalled();
    answers(MAIL);
    await press("Remove");
    expect(apiDel).toHaveBeenCalledWith(`/api/v1/me/identifiers/${GOOGLE.id.value}`);
    await waitFor(() => expect(screen.getByText("Your only way in")).toBeInTheDocument());
    expect(screen.queryByText("Google")).not.toBeInTheDocument();
  });

  it("does not promise that an address is gone while another way has the same one", async () => {
    answers(MAIL, GOOGLE);
    render(<WaysIn />);
    fireEvent.click(await screen.findByRole("button", { name: "Remove A code or a link by mail, jane.doe@example.org" }));
    expect(screen.getByText(/^Google has the same address\. Whoever signs in with a code to it is still you/)).toBeInTheDocument();
    await press("Keep it");
    expect(apiDel).not.toHaveBeenCalled();
  });

  it("says why when the server keeps the only way in", async () => {
    answers(MAIL, GOOGLE);
    apiDel.mockRejectedValueOnce(new ApiError(409, "last_identifier", "x"));
    render(<WaysIn />);
    fireEvent.click(await screen.findByRole("button", { name: "Remove Google, jane.doe@example.org" }));
    await press("Remove");
    expect(await screen.findByRole("alert")).toHaveTextContent("Nothing is removed: it is your only way in.");
  });

  it("counts a wallet of earlier as no way in, and lets it go", async () => {
    answers(MAIL, WALLET);
    render(<WaysIn />);
    expect(await screen.findByText("Your only way in")).toBeInTheDocument();
    expect(screen.getByText("ends in YWrH")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Remove the wallet that ends in YWrH" }));
    expect(screen.getByText(/none of your GRID moves/)).toBeInTheDocument();
  });

  it("says that nothing stands here yet when the list is empty", async () => {
    answers();
    render(<WaysIn />);
    expect(await screen.findByText(/^Nothing stands here yet/)).toBeInTheDocument();
  });

  it("says when the list does not answer, and not that it is empty", async () => {
    apiGet.mockRejectedValue(new Error("boom"));
    render(<WaysIn />);
    await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent("This list does not answer right now"));
    expect(screen.queryByText(/^Nothing stands here yet/)).not.toBeInTheDocument();
  });
});
