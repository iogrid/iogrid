"use client";

import * as React from "react";
import { signOut } from "next-auth/react";
import { useWallet } from "@solana/wallet-adapter-react";
import { useWalletModal } from "@solana/wallet-adapter-react-ui";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { ApiError, browserApi } from "@/lib/api";
import { truncateMiddle } from "@/lib/format";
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
export function PayoutWalletCard() {
  const connected = useWallet();
  const { setVisible } = useWalletModal();
  const [mine, setMine] = React.useState<OwnerWallet | null>(null);
  const [failed, setFailed] = React.useState(false);
  const [busy, setBusy] = React.useState(false);
  const [signInFirst, setSignInFirst] = React.useState<string | null>(null);

  React.useEffect(() => {
    browserApi()
      .get<OwnerWallet>(WALLET)
      .then(setMine)
      .catch(() => setFailed(true));
  }, []);

  const wallet = mine?.wallet;
  const address = connected.publicKey?.toBase58();
  const another = address !== undefined && address !== wallet?.address;

  async function change(step: () => Promise<OwnerWallet>, done: string) {
    setBusy(true);
    setSignInFirst(null);
    try {
      setMine(await step());
      toast.success(done);
    } catch (err) {
      if (err instanceof ApiError && err.code === "sign_in_again") {
        setSignInFirst(err.message);
      } else {
        toast.error((err as Error).message || "That did not work. Please try again.");
      }
    } finally {
      setBusy(false);
    }
  }

  const use = (address: string, sign: (text: Uint8Array) => Promise<Uint8Array>) =>
    change(async () => {
      const ask = await browserApi().post<WalletAsk>(`${WALLET}/ask`, { wallet: address });
      const signature = await sign(new TextEncoder().encode(ask.text));
      return browserApi().post<OwnerWallet>(WALLET, {
        wallet: address,
        number: ask.number,
        signature: encodeSignature(signature),
      });
    }, "This wallet is yours now.");

  const undo = (id: string) =>
    change(() => browserApi().post<OwnerWallet>(`${WALLET}/undo`, { id }), "The change is undone.");

  return (
    <section className="rounded-md border border-border p-4 text-sm">
      <h2 className="text-lg font-semibold">Your wallet for earnings</h2>
      {failed ? (
        <p className="mt-1 text-muted-foreground">Your wallet could not be loaded. Please reload.</p>
      ) : mine === null ? (
        <p className="mt-1 text-muted-foreground">Loading...</p>
      ) : (
        <>
          {wallet ? (
            <p className="mt-1">
              <span className="font-mono" title={wallet.address}>
                {truncateMiddle(wallet.address, 6, 6)}
              </span>{" "}
              <span className="text-muted-foreground">
                {wallet.usable
                  ? "You will be paid to this wallet."
                  : `New. It is used from ${moment(wallet.usable_at)}; nothing is paid before.`}
              </span>
            </p>
          ) : (
            <p className="mt-1 text-muted-foreground">
              None yet. Nothing can be paid out to you until you set one.
            </p>
          )}
          <p className="mt-1 text-muted-foreground">
            You prove that a wallet is yours by signing a text with it. That
            sends nothing and costs nothing.
          </p>

          <div className="mt-3 flex flex-wrap items-center gap-2">
            {another && connected.signMessage ? (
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
              onClick={() => setVisible(true)}
            >
              {address ? "Connect another wallet" : "Connect a wallet"}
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
                  : "Undo"}
              </Button>
            ) : null}
          </div>
          {another && !connected.signMessage ? (
            <p className="mt-2 text-muted-foreground">This wallet cannot sign a text. Use another one.</p>
          ) : null}
        </>
      )}

      {signInFirst ? (
        <div role="alert" className="mt-3 rounded-md border border-border-strong p-3">
          <p>{signInFirst}</p>
          <Button
            type="button"
            className="mt-2"
            onClick={() =>
              signOut({ callbackUrl: `/account?callbackUrl=${encodeURIComponent(HERE)}` })
            }
          >
            Sign in again
          </Button>
        </div>
      ) : null}
    </section>
  );
}

function moment(iso: string): string {
  return new Date(iso).toLocaleString(undefined, {
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
  });
}
