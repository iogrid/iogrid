import * as React from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { ApiError } from "@/lib/api";
import type { OwnerWallet, PayoutWallet } from "@/lib/types";

const FIRST = "7cVfgArCheMR6Cs4t6vz5rfnqd56vZq4ndaBrY5xkxXy";
const SECOND = "9WzDXwBbmkg8ZTbNMqUxvQRAyrZzDsGYdLVL9zYtAWWM";
const PATH = "/api/v1/provide/earnings/wallet";

const { useWallet, setVisible, post, put, signOut } = vi.hoisted(() => ({
  useWallet: vi.fn(),
  setVisible: vi.fn(),
  post: vi.fn(),
  signOut: vi.fn(),
  put: vi.fn(),
}));
vi.mock("@solana/wallet-adapter-react", () => ({ useWallet }));
vi.mock("@solana/wallet-adapter-react-ui", () => ({ useWalletModal: () => ({ setVisible }) }));
vi.mock("next-auth/react", () => ({ signOut }));
vi.mock("@/lib/api", async (original) => ({
  ...(await original<typeof import("@/lib/api")>()),
  browserApi: () => ({ post, put }),
}));

import { EarnedWallet } from "@/components/balance/earned-wallet";
import { Said } from "@/design/sheet";

import { settles } from "./settles";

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
function show(first: OwnerWallet | null, failed = false, goesTo: "balance" | "wallet" | null = "wallet") {
  function Page() {
    const [mine, setMine] = React.useState(first);
    return <EarnedWallet mine={mine} failed={failed} goesTo={goesTo ?? undefined} onChange={setMine} />;
  }
  return render(<Page />, { wrapper: Said });
}

const button = (name: string | RegExp) => screen.findByRole("button", { name });
const press = async (name: string | RegExp) => fireEvent.click(await button(name));
/** What takes something away asks first, and no answer counts in its first second. */
const answer = async (question: RegExp, name: string) => {
  const sheet = await screen.findByRole("dialog", { name: question });
  const says = within(sheet).getByRole("button", { name });
  await settles(says);
  fireEvent.click(says);
};
const OF_HIS = "What your computers earn goes to it.";

beforeEach(() => {
  for (const mock of [useWallet, setVisible, post, put, signOut]) mock.mockReset();
  put.mockResolvedValue({});
  connected(null);
});

describe("the wallet an owner is paid to", () => {
  it("says that his earnings go into his balance, with a wallet and without one", async () => {
    show(none, false, "balance");
    expect(await screen.findByText(/^You have none here, and you need none: what your computers earn comes into your balance\./)).toBeVisible();
    cleanup();
    show(wallet(), false, "balance");
    expect(await screen.findByText(/^What your computers earn comes into your balance, and from there you can send GRID/)).toBeVisible();
    expect(screen.getByRole("link", { name: "Send GRID to it" })).toHaveAttribute("href", "/balance/send");
    cleanup();
    show(wallet(), false, "wallet");
    expect(await screen.findByText(OF_HIS)).toBeVisible();
  });

  it("does not say where they go before it knows", async () => {
    const { container } = show(wallet(), false, null);
    expect(await screen.findByText(/^It ends in/)).toBeVisible();
    expect(container).not.toHaveTextContent(/What your computers earn (goes|comes)/);
    cleanup();
    const second = show(waits(), false, null);
    expect(await screen.findByText(/^Nothing is sent to it before .*\d{1,2}:\d{2}.*\.$/)).toBeVisible();
    expect(second.container).not.toHaveTextContent(/What your computers earn (goes|comes)/);
  });

  it("says beside the button what a new wallet changes, and where he changes that", async () => {
    const CHANGES =
      "From then on what your computers earn goes to that wallet, not into your balance. " +
      "You change that under Send to my wallet, with “Keep it here”.";
    const PING = "With a Ping wallet it keeps coming into your balance.";
    connected(SECOND);
    const { container } = show(wallet(), false, "balance");
    expect(await button("Use the one that ends in AWWM")).toBeVisible();
    expect(container).toHaveTextContent(CHANGES);
    expect(container).not.toHaveTextContent(PING);
    expect(screen.getByRole("link", { name: "Send to my wallet" })).toHaveAttribute("href", "/balance/send");
    cleanup();

    // Without a wallet that page has nothing to change yet, so there is no link to it.
    const second = show({ ...none, connects_ping: true }, false, "balance");
    expect(await button("Use the one that ends in AWWM")).toBeVisible();
    expect(second.container).toHaveTextContent(`${CHANGES} ${PING}`);
    expect(screen.queryByRole("link", { name: "Send to my wallet" })).toBeNull();
  });

  it("says that nothing is paid without one, and lets him connect one", async () => {
    show(none);
    expect(screen.getByText(/Nothing can be sent to you before you connect one/)).toBeVisible();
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
    await press("Use the one that ends in kxXy");

    expect(await screen.findByText(/^What your computers earn goes to it from .*\d{1,2}:\d{2}.* on\. Nothing is sent before\.$/)).toBeVisible();
    expect(screen.getByText(/^This wallet is used from .* on\.$/)).toBeVisible();
    expect(post.mock.calls).toEqual([
      [`${PATH}/ask`, { wallet: FIRST }],
      [PATH, { wallet: FIRST, number: "n-1", signature: "15T" }],
    ]);
    expect(sign).toHaveBeenCalledWith(new TextEncoder().encode("Pay me here"));
  });

  it("offers no change to the wallet he has", async () => {
    connected(FIRST);
    show(wallet());
    expect(screen.getByText(OF_HIS)).toBeVisible();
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

    // Without a wallet before it, the way back and Disconnect would be the same.
    show(waits({ ping: true }));
    expect(screen.queryByRole("button", { name: /^Undo/ })).toBeNull();
    post.mockResolvedValue(none);
    await press("Disconnect the wallet that ends in kxXy");
    expect(post).not.toHaveBeenCalled();
    await answer(/^Disconnect the wallet/, "Disconnect");
    expect(await screen.findByText(/^You have none here yet/)).toBeVisible();
    expect(post).toHaveBeenCalledWith(`${PATH}/disconnect`, { id: "w-1" });
    cleanup();
    show(waits({ ping: true, before: SECOND }));
    expect(await button("Undo, back to the one that ends in AWWM")).toBeVisible();
    expect(await button(/^Disconnect/)).toBeVisible();
  });

  it("undoes a change while the new wallet waits, and names the one that comes back", async () => {
    post.mockResolvedValue(wallet());
    show(waits({ id: "w-2", address: SECOND, before: FIRST }));
    await press("Undo, back to the one that ends in kxXy");
    expect(post).not.toHaveBeenCalled();
    await answer(/^Go back to the wallet/, "Go back");
    expect(await screen.findByText(OF_HIS)).toBeVisible();
    expect(post).toHaveBeenCalledWith(`${PATH}/undo`, { id: "w-2" });
    expect(screen.getByText("Your wallet is the one that ends in kxXy again.")).toBeVisible();
  });

  it("offers only the way back for the wallet from before: to set it again would begin a new wait", async () => {
    connected(FIRST);
    show(waits({ id: "w-2", address: SECOND, before: FIRST }));
    expect(await button("Undo, back to the one that ends in kxXy")).toBeVisible();
    expect(screen.queryByRole("button", { name: /^Use / })).toBeNull();
  });

  it("disconnects a new wallet that has none before it", async () => {
    connected(FIRST);
    post.mockResolvedValue(none);
    show(waits({ id: "w-2", address: SECOND }));
    expect(await button("Use the one that ends in kxXy")).toBeVisible(); // it does not come back by itself
    expect(screen.queryByRole("button", { name: /^Undo/ })).toBeNull();
    await press("Disconnect the wallet that ends in AWWM");
    expect(post).not.toHaveBeenCalled();
    await answer(/^Disconnect the wallet/, "Disconnect");
    expect(await screen.findByText(/^You have none here yet/)).toBeVisible();
    expect(post).toHaveBeenCalledWith(`${PATH}/disconnect`, { id: "w-2" });
    expect(screen.getByText("Your wallet is disconnected. Nothing more is sent to it.")).toBeVisible();
    // And to one that he connects later, nothing goes by itself.
    expect(put).toHaveBeenCalledWith("/api/v1/provide/earnings/choice", { goes_to: "balance" });
  });

  it("asks him to sign in again when his sign-in is too old, and brings him back", async () => {
    const sign = connected(SECOND);
    post.mockRejectedValue(new ApiError(403, "sign_in_again", "Sign in again first."));
    show(wallet());
    await press("Use the one that ends in AWWM");
    expect(await screen.findByRole("alert")).toHaveTextContent("Sign in again first.");
    await press("Sign in again");
    expect(signOut).toHaveBeenCalledWith({
      callbackUrl: "/in?to=%2Fbalance%2Fearned",
    });
    expect(sign).not.toHaveBeenCalled();
    expect(screen.getByText(OF_HIS)).toBeVisible();
  });

  it.each([
    ["User rejected the request.", "You did not confirm it in your wallet. Nothing was changed."],
    ["Internal JSON-RPC error.", "Your wallet did not answer. Nothing was changed. Open your wallet, then try again."],
  ])("keeps his wallet when the new one does not sign: %s", async (said, words) => {
    connected(SECOND, vi.fn(async () => Promise.reject(new Error(said))));
    post.mockResolvedValue({ number: "n-1", text: "Pay me here", good_until: "" });
    show(wallet());
    await press("Use the one that ends in AWWM");
    expect((await screen.findByRole("alert")).textContent).toBe(words);
    expect(post).toHaveBeenCalledTimes(1);
    expect(screen.getByText(OF_HIS)).toBeVisible();
  });

  it.each([
    [new TypeError("Failed to fetch"), /^There is no connection right now\. Try again\.$/],
    [new ApiError(400, "bad_signature", "the wallet did not sign this text"), /which account is chosen in your wallet, then try again/],
    [new ApiError(409, "number_expired", "this text is no longer good. Sign a new one"), /That took longer than five minutes/],
    [new ApiError(409, "wallet_taken", "x"), /belongs to somebody else at ioGrid.*Connect another wallet/],
    [new ApiError(400, "bad_wallet", "x"), /Nothing can be sent to this address/],
    [new ApiError(409, "nothing_to_undo", "x"), /there is no way back/],
    [new ApiError(502, "http_error", "Bad Gateway"), /^That did not work\. Try again in a moment\.$/],
  ])("says in plain words what went wrong: %s", async (err, words) => {
    connected(SECOND);
    post.mockRejectedValue(err);
    show(wallet());
    await press("Use the one that ends in AWWM");
    expect((await screen.findByRole("alert")).textContent).toMatch(words);

    // It stays until he does something.
    expect(screen.getByRole("alert")).toBeVisible();
    await press("Connect another wallet");
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("does not say that he has none when the server does not answer", () => {
    show(null, true);
    expect(screen.getByText(/^Your wallet does not answer right now/)).toBeVisible();
    expect(screen.queryByText(/You have none/)).toBeNull();
    expect(screen.queryByRole("button")).toBeNull();
  });
});
