import * as React from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { ApiError } from "@/lib/api";
import type { OwnerWallet, PayoutWallet } from "@/lib/types";

const FIRST = "7cVfgArCheMR6Cs4t6vz5rfnqd56vZq4ndaBrY5xkxXy";
const SECOND = "9WzDXwBbmkg8ZTbNMqUxvQRAyrZzDsGYdLVL9zYtAWWM";
const PATH = "/api/v1/provide/earnings/wallet";

const { useWallet, setVisible, post, signOut, toastSuccess } = vi.hoisted(() => ({
  useWallet: vi.fn(),
  setVisible: vi.fn(),
  post: vi.fn(),
  signOut: vi.fn(),
  toastSuccess: vi.fn(),
}));
vi.mock("@solana/wallet-adapter-react", () => ({ useWallet }));
vi.mock("@solana/wallet-adapter-react-ui", () => ({ useWalletModal: () => ({ setVisible }) }));
vi.mock("next-auth/react", () => ({ signOut }));
vi.mock("sonner", () => ({ toast: { success: toastSuccess } }));
vi.mock("@/lib/api", async (original) => ({
  ...(await original<typeof import("@/lib/api")>()),
  browserApi: () => ({ post }),
}));

import { PayoutWalletCard } from "@/app/provider/earnings/wallet";

const DAY = 24 * 3600_000;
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
const waits = (more: Partial<PayoutWallet> = {}) =>
  wallet({ usable: false, usable_at: new Date(Date.now() + 2 * DAY).toISOString(), ...more });
const none: OwnerWallet = { network: "devnet", wallet: null };

function connected(address: string | null, signMessage = vi.fn(async () => new Uint8Array([0, 1, 2]))) {
  useWallet.mockReturnValue({
    wallets: [{ readyState: "Installed" }],
    connected: address !== null,
    publicKey: address ? { toBase58: () => address } : null,
    signMessage: address ? signMessage : undefined,
  });
  return signMessage;
}

/** The page around it: it knows what the ledger says. */
function show(first: OwnerWallet | null, failed = false, goesTo?: "balance" | "wallet") {
  function Page() {
    const [mine, setMine] = React.useState(first);
    return <PayoutWalletCard mine={mine} failed={failed} goesTo={goesTo} onChange={setMine} />;
  }
  return render(<Page />);
}

const button = (name: string | RegExp) => screen.findByRole("button", { name });
const press = async (name: string | RegExp) => fireEvent.click(await button(name));

beforeEach(() => {
  for (const mock of [useWallet, setVisible, post, signOut, toastSuccess]) mock.mockReset();
  connected(null);
});

describe("the wallet an owner is paid to", () => {
  it("says that his earnings go into his balance, with a wallet and without one", async () => {
    show(none, false, "balance");
    expect(await screen.findByText(/^None yet, and you need none: what you earn goes into your balance\./)).toBeVisible();
    cleanup();
    show(wallet(), false, "balance");
    expect(await screen.findByText(/^Your earnings go into your balance, not to this wallet\./)).toBeVisible();
    cleanup();
    show(wallet(), false, "wallet");
    expect(await screen.findByText("Your earnings go to this wallet.")).toBeVisible();
  });

  it("says that nothing is paid without one, and lets him connect one", async () => {
    show(none);
    expect(screen.getByText(/Nothing can be paid out to you until you connect one/)).toBeVisible();
    await press("Connect a wallet");
    expect(setVisible).toHaveBeenCalledWith(true);
    expect(post).not.toHaveBeenCalled();
  });

  it("lets the wallet sign the text of the ledger, and says from when on it is paid to", async () => {
    const sign = connected(FIRST);
    post.mockImplementation(async (path: string) =>
      path === `${PATH}/ask`
        ? { number: "n-1", text: "Pay me here", good_until: "2026-12-20T10:05:00Z" }
        : waits(),
    );
    show(none);
    await press(/^Use 7cVf/);

    expect(await screen.findByText(/^From .*\d{1,2}:\d{2}.* on your earnings go to this wallet\. Nothing is paid before\.$/)).toBeVisible();
    expect(toastSuccess).toHaveBeenCalledWith(expect.stringMatching(/^From .* on your earnings go to this wallet\.$/));
    expect(post.mock.calls).toEqual([
      [`${PATH}/ask`, { wallet: FIRST }],
      [PATH, { wallet: FIRST, number: "n-1", signature: "15T" }],
    ]);
    expect(sign).toHaveBeenCalledWith(new TextEncoder().encode("Pay me here"));
  });

  it("offers no change to the wallet he has", async () => {
    connected(FIRST);
    show(wallet());
    expect(screen.getByText("Your earnings go to this wallet.")).toBeVisible();
    expect(screen.queryByRole("button", { name: /^(Use|Undo)/ })).toBeNull();
  });

  it("offers his Ping wallet only where that is set, and lets go of one that is connected", async () => {
    show(none);
    expect(screen.queryByRole("button", { name: /Ping/ })).toBeNull();
    cleanup();
    show({ ...none, connects_ping: true });
    expect(await button("Connect my Ping wallet")).toBeVisible();
    cleanup();

    // Any wallet can be disconnected, with a word of Ping or without.
    show(wallet());
    expect(await button(/^Disconnect/)).toBeVisible();
    expect(screen.queryByRole("button", { name: /Ping/ })).toBeNull();
    cleanup();

    // Without a wallet before it, Undo and Disconnect would be the same.
    show(waits({ ping: true }));
    expect(screen.queryByRole("button", { name: /^Undo/ })).toBeNull();
    post.mockResolvedValue(none);
    await press(/^Disconnect/);
    expect(await screen.findByText(/^None yet/)).toBeVisible();
    expect(post).toHaveBeenCalledWith(`${PATH}/disconnect`, { id: "w-1" });
    cleanup();
    show(waits({ ping: true, before: SECOND }));
    expect(await button(/^Undo, back to 9WzD/)).toBeVisible();
    expect(await button(/^Disconnect/)).toBeVisible();
  });

  it("undoes a change while the new wallet waits, and names the one that comes back", async () => {
    post.mockResolvedValue(wallet());
    show(waits({ id: "w-2", address: SECOND, before: FIRST }));
    await press(/^Undo, back to 7cVf/);
    expect(await screen.findByText("Your earnings go to this wallet.")).toBeVisible();
    expect(post).toHaveBeenCalledWith(`${PATH}/undo`, { id: "w-2" });
    expect(toastSuccess).toHaveBeenCalledWith("Your earnings go to 7cVf…kxXy again.");
  });

  it("offers only Undo for the wallet from before: to set it again would begin a new wait", async () => {
    connected(FIRST);
    show(waits({ id: "w-2", address: SECOND, before: FIRST }));
    expect(await button(/^Undo, back to 7cVf/)).toBeVisible();
    expect(screen.queryByRole("button", { name: /^Use / })).toBeNull();
  });

  it("disconnects a new wallet that has none before it", async () => {
    connected(FIRST);
    post.mockResolvedValue(none);
    show(waits({ id: "w-2", address: SECOND }));
    expect(await button(/^Use 7cVf/)).toBeVisible(); // it does not come back by itself
    expect(screen.queryByRole("button", { name: /^Undo/ })).toBeNull();
    await press(/^Disconnect/);
    expect(await screen.findByText(/^None yet/)).toBeVisible();
    expect(post).toHaveBeenCalledWith(`${PATH}/disconnect`, { id: "w-2" });
    expect(screen.getByText("Your wallet is disconnected. Nothing more is sent to it.")).toBeVisible();
  });

  it("asks him to sign in again when his sign-in is too old, and brings him back", async () => {
    const sign = connected(SECOND);
    post.mockRejectedValue(new ApiError(403, "sign_in_again", "Sign in again first."));
    show(wallet());
    await press(/^Use 9WzD/);
    expect(await screen.findByRole("alert")).toHaveTextContent("Sign in again first.");
    await press("Sign in again");
    expect(signOut).toHaveBeenCalledWith({
      callbackUrl: "/account?callbackUrl=%2Fprovider%2Fearnings",
    });
    expect(sign).not.toHaveBeenCalled();
    expect(screen.getByText("Your earnings go to this wallet.")).toBeVisible();
  });

  it.each([
    ["User rejected the request.", "You did not sign. Nothing was changed."],
    ["Internal JSON-RPC error.", "Your wallet could not sign. Nothing was changed. Open your wallet, then try again."],
  ])("keeps his wallet when the new one does not sign: %s", async (said, words) => {
    connected(SECOND, vi.fn(async () => Promise.reject(new Error(said))));
    post.mockResolvedValue({ number: "n-1", text: "Pay me here", good_until: "" });
    show(wallet());
    await press(/^Use 9WzD/);
    expect((await screen.findByRole("alert")).textContent).toBe(words);
    expect(post).toHaveBeenCalledTimes(1);
    expect(screen.getByText("Your earnings go to this wallet.")).toBeVisible();
  });

  it.each([
    [new TypeError("Failed to fetch"), /^No connection\. Please try again\.$/],
    [new ApiError(400, "bad_signature", "the wallet did not sign this text"), /which account is chosen in your wallet, then try again/],
    [new ApiError(409, "number_expired", "this text is no longer good. Sign a new one"), /Try again and sign the new text/],
    [new ApiError(409, "wallet_taken", "x"), /belongs to another ioGrid account.*Connect another wallet/],
    [new ApiError(400, "bad_wallet", "x"), /Nobody can be paid to this address/],
    [new ApiError(409, "nothing_to_undo", "x"), /cannot be undone/],
    [new ApiError(502, "http_error", "Bad Gateway"), /^That did not work\. Please try again in a moment\.$/],
  ])("says in plain words what went wrong: %s", async (err, words) => {
    connected(SECOND);
    post.mockRejectedValue(err);
    show(wallet());
    await press(/^Use 9WzD/);
    expect((await screen.findByRole("alert")).textContent).toMatch(words);

    // It stays until he does something.
    expect(screen.getByRole("alert")).toBeVisible();
    await press("Connect another wallet");
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("does not say that he has none when the server does not answer", () => {
    show(null, true);
    expect(screen.getByText(/did not say which wallet you have/)).toBeVisible();
    expect(screen.queryByText(/None yet/)).toBeNull();
    expect(screen.queryByRole("button")).toBeNull();
  });
});
