"use client";

import * as React from "react";
import { signOut } from "next-auth/react";
import { useWallet } from "@solana/wallet-adapter-react";
import { useWalletModal } from "@solana/wallet-adapter-react-ui";
import { toast } from "sonner";
import { GetWallet } from "@/components/wallet/get-wallet";
import { Button } from "@/components/ui/button";
import { ApiError, browserApi } from "@/lib/api";
import { formatWhen, truncateMiddle } from "@/lib/format";
import { encodeSignature } from "@/lib/solana/siws";
import type { OwnerWallet, WalletAsk } from "@/lib/types";

const WALLET = "/api/v1/provide/earnings/wallet";
const HERE = "/provider/earnings";

/**
 * The wallet an owner is paid to (ADR 0009, section 5). It is one of its own,
 * apart from the wallets for signing in and for buying. The wallet signs a text
 * of the ledger, a new one waits before it is used, and a change can be undone
 * while it waits.
 */
export function PayoutWalletCard({
  mine,
  failed,
  onChange,
}: {
  /** null: not known yet. */
  mine: OwnerWallet | null;
  failed: boolean;
  onChange: (mine: OwnerWallet) => void;
}) {
  const connected = useWallet();
  const { setVisible } = useWalletModal();
  const [busy, setBusy] = React.useState(false);
  // What went wrong stays until he does something.
  const [problem, setProblem] = React.useState<{ text: string; signIn?: boolean } | null>(null);

  const wallet = mine?.wallet;
  const address = connected.publicKey?.toBase58();
  const another = address !== undefined && address !== wallet?.address;
  // The wallet from before comes back with Undo, at once. To set it again would begin a new wait.
  const undoIsTheWay = another && !wallet?.usable && address === wallet?.before;

  async function change(step: () => Promise<OwnerWallet>, done: (now: OwnerWallet) => string) {
    setBusy(true);
    setProblem(null);
    try {
      const now = await step();
      onChange(now);
      toast.success(done(now));
    } catch (err) {
      setProblem(
        err instanceof ApiError && err.code === "sign_in_again"
          ? { text: err.message, signIn: true }
          : { text: inPlainWords(err) },
      );
    } finally {
      setBusy(false);
    }
  }

  const use = (address: string, sign: (text: Uint8Array) => Promise<Uint8Array>) =>
    change(
      async () => {
        const ask = await browserApi().post<WalletAsk>(`${WALLET}/ask`, { wallet: address });
        const signature = await sign(new TextEncoder().encode(ask.text)).catch((err) => {
          throw new NotSigned(err instanceof Error ? err.message : "");
        });
        return browserApi().post<OwnerWallet>(WALLET, {
          wallet: address,
          number: ask.number,
          signature: encodeSignature(signature),
        });
      },
      ({ wallet }) =>
        wallet && !wallet.usable
          ? `From ${formatWhen(wallet.usable_at)} on your earnings go to this wallet.`
          : "Your earnings go to this wallet.",
    );

  const undo = (id: string) =>
    change(
      () => browserApi().post<OwnerWallet>(`${WALLET}/undo`, { id }),
      ({ wallet }) =>
        wallet
          ? `Your earnings go to ${truncateMiddle(wallet.address, 4, 4)} again.`
          : "You have no wallet now.",
    );

  return (
    <section id="wallet" className="rounded-md border border-border p-4 text-sm">
      <h2 className="text-lg font-semibold">Your wallet for earnings</h2>
      {mine === null ? (
        <p className="mt-1 text-muted-foreground">
          {failed
            ? "The server did not say which wallet you have. This page asks again by itself."
            : "Loading..."}
        </p>
      ) : (
        <>
          {wallet ? (
            <p className="mt-1">
              <span className="font-mono" title={wallet.address}>
                {truncateMiddle(wallet.address, 6, 6)}
              </span>{" "}
              <span className="text-muted-foreground">
                {wallet.usable
                  ? "Your earnings go to this wallet."
                  : `From ${formatWhen(wallet.usable_at)} on your earnings go to this wallet. Nothing is paid before.`}
              </span>
            </p>
          ) : (
            <>
              <p className="mt-1 text-muted-foreground">
                None yet. Nothing can be paid out to you until you connect one.
              </p>
              <GetWallet>
                If that takes you longer than five minutes, we ask you to sign in once more before
                you choose where your money goes.
              </GetWallet>
            </>
          )}
          <p className="mt-2 text-muted-foreground">
            You prove that a wallet is yours by signing a text with it. That
            sends nothing and costs nothing.
          </p>

          <div className="mt-3 flex flex-wrap items-center gap-2">
            {another && !undoIsTheWay && connected.signMessage ? (
              <Button
                type="button"
                disabled={busy}
                onClick={() => use(address, connected.signMessage!)}
              >
                {busy ? "Look at your wallet..." : `Use ${truncateMiddle(address, 4, 4)}`}
              </Button>
            ) : null}
            <Button
              type="button"
              variant="outline"
              disabled={busy}
              onClick={() => {
                setProblem(null);
                setVisible(true);
              }}
            >
              {address || wallet ? "Connect another wallet" : "Connect a wallet"}
            </Button>
            {wallet && !wallet.usable ? (
              <Button
                type="button"
                variant="outline"
                disabled={busy}
                onClick={() => undo(wallet.id)}
              >
                {wallet.before
                  ? `Undo, back to ${truncateMiddle(wallet.before, 4, 4)}`
                  : "Undo, you then have no wallet"}
              </Button>
            ) : null}
          </div>
          {another && !connected.signMessage ? (
            <p className="mt-2 text-muted-foreground">This wallet cannot sign a text. Use another one.</p>
          ) : null}
        </>
      )}

      {problem ? (
        <div role="alert" className="mt-3 rounded-md border border-border-strong p-3">
          <p>{problem.text}</p>
          {problem.signIn ? (
            <Button
              type="button"
              className="mt-2"
              onClick={() =>
                signOut({ callbackUrl: `/account?callbackUrl=${encodeURIComponent(HERE)}` })
              }
            >
              Sign in again
            </Button>
          ) : null}
        </div>
      ) : null}
    </section>
  );
}

/** The wallet did not sign. Its words are for programmers. */
class NotSigned extends Error {}

/** What went wrong, and what he can do now. */
function inPlainWords(err: unknown): string {
  if (err instanceof NotSigned) {
    return /reject|denied|declin|cancel/i.test(err.message)
      ? "You did not sign. Nothing was changed."
      : "Your wallet could not sign. Nothing was changed. Open your wallet, then try again.";
  }
  if (!(err instanceof ApiError)) return "No connection. Please try again.";
  switch (err.code) {
    case "bad_signature":
      return "The signature does not belong to this wallet. Nothing was changed. Look which account is chosen in your wallet, then try again.";
    case "number_expired":
      return "That took longer than five minutes, so the text is no longer good. Nothing was changed. Try again and sign the new text.";
    case "wallet_taken":
      return "This wallet belongs to another ioGrid account. Nothing was changed. Connect another wallet.";
    case "bad_wallet":
      return "Nobody can be paid to this address. Nothing was changed. Connect another wallet.";
    case "nothing_to_undo":
      return "Your new wallet is in use already, so this cannot be undone. Connect the other wallet and use it again.";
    default:
      return "That did not work. Please try again in a moment.";
  }
}
