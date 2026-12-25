import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { ApiError } from "@/lib/api";
import type { OwnerWallet, PayoutWallet } from "@/lib/types";

const FIRST = "7cVfgArCheMR6Cs4t6vz5rfnqd56vZq4ndaBrY5xkxXy";
const SECOND = "9WzDXwBbmkg8ZTbNMqUxvQRAyrZzDsGYdLVL9zYtAWWM";
const PATH = "/api/v1/provide/earnings/wallet";

const { useWallet, setVisible, get, post, signOut, toastError } = vi.hoisted(() => ({
  useWallet: vi.fn(),
  setVisible: vi.fn(),
  get: vi.fn(),
  post: vi.fn(),
  signOut: vi.fn(),
  toastError: vi.fn(),
}));
vi.mock("@solana/wallet-adapter-react", () => ({ useWallet }));
vi.mock("@solana/wallet-adapter-react-ui", () => ({ useWalletModal: () => ({ setVisible }) }));
vi.mock("next-auth/react", () => ({ signOut }));
vi.mock("sonner", () => ({ toast: { error: toastError, success: vi.fn() } }));
vi.mock("@/lib/api", async (original) => ({
  ...(await original<typeof import("@/lib/api")>()),
  browserApi: () => ({ get, post }),
}));

import { PayoutWalletCard } from "@/app/provider/earnings/wallet";

const wallet = (more: Partial<PayoutWallet> = {}): OwnerWallet => ({
  network: "devnet",
  wallet: {
    id: "w-1",
    address: FIRST,
    set_at: "2026-12-20T10:00:00Z",
    usable_at: "2026-12-21T10:00:00Z",
    usable: true,
    ...more,
  },
});
const none: OwnerWallet = { network: "devnet", wallet: null };

function connected(address: string | null, signMessage = vi.fn(async () => new Uint8Array([0, 1, 2]))) {
  useWallet.mockReturnValue({
    publicKey: address ? { toBase58: () => address } : null,
    signMessage: address ? signMessage : undefined,
  });
  return signMessage;
}

beforeEach(() => {
  for (const mock of [useWallet, setVisible, get, post, signOut, toastError]) mock.mockReset();
  connected(null);
  get.mockResolvedValue(none);
});

describe("the wallet an owner is paid to", () => {
  it("says that nothing is paid without one, and lets him connect one", async () => {
    render(<PayoutWalletCard />);
    expect(await screen.findByText(/Nothing can be paid out to you until you set one/)).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "Connect a wallet" }));
    expect(setVisible).toHaveBeenCalledWith(true);
    expect(post).not.toHaveBeenCalled();
  });

  it("lets the wallet sign the text of the ledger, and sets it with that signature", async () => {
    const sign = connected(FIRST);
    post.mockImplementation(async (path: string) =>
      path === `${PATH}/ask`
        ? { number: "n-1", text: "Pay me here", good_until: "2026-12-20T10:05:00Z" }
        : wallet({ usable: false, usable_at: "2026-12-21T10:00:00Z" }),
    );
    render(<PayoutWalletCard />);
    fireEvent.click(await screen.findByRole("button", { name: /^Use 7cVf/ }));

    expect(await screen.findByText(/nothing is paid before/)).toBeVisible();
    expect(post.mock.calls).toEqual([
      [`${PATH}/ask`, { wallet: FIRST }],
      [PATH, { wallet: FIRST, number: "n-1", signature: "15T" }],
    ]);
    expect(sign).toHaveBeenCalledWith(new TextEncoder().encode("Pay me here"));
  });

  it("offers no change to the wallet he has", async () => {
    connected(FIRST);
    get.mockResolvedValue(wallet());
    render(<PayoutWalletCard />);
    expect(await screen.findByText("You will be paid to this wallet.")).toBeVisible();
    expect(screen.queryByRole("button", { name: /^Use / })).toBeNull();
    expect(screen.queryByRole("button", { name: /^Undo/ })).toBeNull();
  });

  it("undoes a change while the new wallet waits, and names the one that comes back", async () => {
    get.mockResolvedValue(wallet({ id: "w-2", address: SECOND, usable: false, before: FIRST }));
    post.mockResolvedValue(wallet());
    render(<PayoutWalletCard />);
    fireEvent.click(await screen.findByRole("button", { name: /^Undo, back to 7cVf/ }));
    expect(await screen.findByText("You will be paid to this wallet.")).toBeVisible();
    expect(post).toHaveBeenCalledWith(`${PATH}/undo`, { id: "w-2" });
  });

  it("asks him to sign in again when his sign-in is too old, and brings him back", async () => {
    const sign = connected(SECOND);
    get.mockResolvedValue(wallet());
    post.mockRejectedValue(new ApiError(403, "sign_in_again", "Sign in again first."));
    render(<PayoutWalletCard />);
    fireEvent.click(await screen.findByRole("button", { name: /^Use 9WzD/ }));
    fireEvent.click(await screen.findByRole("button", { name: "Sign in again" }));
    expect(signOut).toHaveBeenCalledWith({
      callbackUrl: "/account?callbackUrl=%2Fprovider%2Fearnings",
    });
    expect(sign).not.toHaveBeenCalled();
    expect(screen.getByText("You will be paid to this wallet.")).toBeVisible();
  });

  it("keeps the wallet when the owner does not sign, and when the ledger refuses", async () => {
    connected(SECOND, vi.fn(async () => Promise.reject(new Error("User rejected the request."))));
    get.mockResolvedValue(wallet());
    post.mockResolvedValue({ number: "n-1", text: "Pay me here", good_until: "" });
    render(<PayoutWalletCard />);
    fireEvent.click(await screen.findByRole("button", { name: /^Use 9WzD/ }));
    await waitFor(() => expect(toastError).toHaveBeenCalledWith("User rejected the request."));
    expect(post).toHaveBeenCalledTimes(1);
    expect(screen.getByText("You will be paid to this wallet.")).toBeVisible();
  });

  it("does not say that he has none when the server does not answer", async () => {
    get.mockRejectedValue(new Error("no answer"));
    render(<PayoutWalletCard />);
    expect(await screen.findByText(/could not be loaded/)).toBeVisible();
    expect(screen.queryByText(/None yet/)).toBeNull();
    expect(screen.queryByRole("button")).toBeNull();
  });
});
