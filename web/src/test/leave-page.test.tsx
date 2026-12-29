/** /you/leave: what stands in the way, what is given up, seven days, and the way back. */
import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";

import { inTheWay, type LeavingAnswer, LeavePage } from "@/components/you/leave";
import { ApiError } from "@/lib/api";

const api = { get: vi.fn(), post: vi.fn(), del: vi.fn() };
vi.mock("@/lib/api", async (real) => ({ ...(await real<typeof import("@/lib/api")>()), browserApi: () => api }));
vi.mock("next-auth/react", () => ({ signOut: vi.fn() }));

const nothing: LeavingAnswer = {
  leaving: null,
  workspaces: [{ id: "w", name: "ann", others: 0, closed: false }],
  open: { orders: 0, topups: 0, payouts: 0, subscription: false, balance: "0", earned: "0" },
};
const day = new Date(Date.now() + 7 * 86_400_000).toISOString();
const asked = (more = {}) => ({ asked_at: new Date().toISOString(), ends_at: day, gives_up: "0", held: "", begun: false, ...more });
const show = (more: Partial<LeavingAnswer>) => {
  api.get.mockResolvedValue({ ...nothing, ...more });
  render(<LeavePage />);
};
const button = (name: string) => screen.findByRole("button", { name });
/** Nothing in a sheet can be pressed before it has stood there for a moment. */
const yes = async (name: string) => {
  const b = await within(await screen.findByRole("dialog")).findByRole("button", { name });
  await waitFor(() => {
    fireEvent.click(b);
    expect(api.post).toHaveBeenCalled();
  });
};

beforeEach(() => Object.values(api).forEach((f) => f.mockReset().mockResolvedValue(undefined)));

describe("deleting the account", () => {
  it("asks once more, and then for nothing but the seven days", async () => {
    show({});
    fireEvent.click(await button("Delete my account"));
    expect(api.post).not.toHaveBeenCalled();
    expect(await screen.findByRole("dialog")).toHaveTextContent("Delete your account in seven days?");
    await yes("Delete it in seven days");
    expect(api.post).toHaveBeenCalledWith("/api/v1/me/leaving", { gives_up: "0" });
  });

  it("gives up exactly the amount that stood there", async () => {
    show({ open: { ...nothing.open, balance: "9007199254740993", earned: "1500000000" } });
    expect(await button("Delete my account")).toBeDisabled();
    const box = screen.getByRole("checkbox", { name: /I give up 9,007,200\.75 GRID/ });
    expect(screen.getByText(/1\.5 of them your computers have earned/)).toBeInTheDocument();
    fireEvent.click(box);
    fireEvent.click(await button("Delete my account"));
    await yes("Delete it in seven days");
    expect(api.post).toHaveBeenCalledWith("/api/v1/me/leaving", { gives_up: "9007200754740993" });
  });

  it("asks anew when more came in after the box was ticked", async () => {
    show({ open: { ...nothing.open, balance: "1000000000" } });
    fireEvent.click(await screen.findByRole("checkbox"));
    expect(await button("Delete my account")).toBeEnabled();
    api.get.mockResolvedValue({ ...nothing, open: { ...nothing.open, balance: "2000000000" } });
    api.post.mockRejectedValue(new ApiError(409, "balance", "no"));
    fireEvent.click(await button("Delete my account"));
    await yes("Delete it in seven days");
    expect(await screen.findByRole("alert")).toHaveTextContent("More GRID came in meanwhile.");
    await waitFor(() => expect(screen.getByRole("checkbox", { name: /I give up 2 GRID/ })).not.toBeChecked());
    expect(await button("Delete my account")).toBeDisabled();
  });

  it("names each thing that has to end first, with its way out", async () => {
    const all = inTheWay({
      ...nothing,
      workspaces: [{ id: "w", name: "Garden", others: 2, closed: false }],
      open: { orders: 1, topups: 1, payouts: 1, subscription: true, balance: "0", earned: "0" },
    });
    expect(all.map((a) => [a.key, a.way?.href])).toEqual([
      ["w", "/you/team?workspace=w"],
      ["orders", "/home"],
      ["topups", "/balance"],
      ["payouts", "/balance/earned"],
      ["subscription", undefined],
    ]);
    show({ open: { ...nothing.open, orders: 2 } });
    expect(await screen.findByRole("list", { name: "What has to end first" })).toHaveTextContent("2 phones, builds or programs run for you now");
    expect(await button("Delete my account")).toBeDisabled();
  });

  it("wants a new sign-in, and has the button for it", async () => {
    show({});
    api.post.mockRejectedValue(new ApiError(403, "sign_in_again", "where your money goes"));
    fireEvent.click(await button("Delete my account"));
    await yes("Delete it in seven days");
    expect(await screen.findByRole("alert")).toHaveTextContent("Sign in once more first");
    expect(await button("Sign in again")).toBeInTheDocument();
  });

  it("says the day, and one press keeps the account", async () => {
    show({ leaving: asked() });
    expect(await screen.findByRole("heading", { level: 1, name: /^Your account goes: .+\.$/ })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Delete my account" })).toBeNull();
    fireEvent.click(await button("Keep my account"));
    await waitFor(() => expect(api.del).toHaveBeenCalledWith("/api/v1/me/leaving"));
  });

  it("says why it waits, and what came in since can be given up", async () => {
    show({ leaving: asked({ held: "balance", gives_up: "1000000000" }), open: { ...nothing.open, balance: "3000000000" } });
    expect(await screen.findByRole("heading", { level: 1, name: "Your account is still here." })).toBeInTheDocument();
    expect(screen.getByText(/More GRID came in after you had asked/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("checkbox", { name: /I give up 3 GRID/ }));
    fireEvent.click(await button("Give them up"));
    await yes("Give them up");
    expect(api.post).toHaveBeenCalledWith("/api/v1/me/leaving", { gives_up: "3000000000" });
  });

  it("says that a computer has to rest before what it earns can go", async () => {
    show({ leaving: asked({ held: "working" }) });
    expect(await screen.findByText(/A computer of yours worked for somebody on that day/)).toHaveTextContent("Pause it");
  });

  it("offers nothing any more once it has begun, and nothing at all while nobody can say what would go", async () => {
    show({ leaving: asked({ begun: true }) });
    expect(await screen.findByText("Your account is being deleted.")).toBeInTheDocument();
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("does not offer it when a service is away", async () => {
    api.get.mockRejectedValue(new ApiError(503, "unavailable", "away"));
    render(<LeavePage />);
    expect(await screen.findByText(/so nothing can be deleted/)).toBeInTheDocument();
    expect(screen.queryByRole("button")).toBeNull();
  });
});
