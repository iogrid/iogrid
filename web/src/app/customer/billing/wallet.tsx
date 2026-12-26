"use client";

import { PingWallet, lastFour } from "@/components/wallet/ping-wallet";
import { formatWhen } from "@/lib/format";
import type { OwnerWallet } from "@/lib/types";
import { SendToWallet } from "./send";

/**
 * The wallet of whoever is signed in, a choice and nothing more: his tokens are good here
 * without one. It is the same wallet that an owner of machines is paid to.
 */
export function Wallet({
  mine,
  set,
  workspace,
  person,
  available,
  moved,
}: {
  mine: OwnerWallet | null;
  set: (mine: OwnerWallet) => void;
  workspace: string;
  /** The id of whoever is signed in. */
  person?: string;
  /** What is in the balance. */
  available?: string;
  /** The balance is another one now. */
  moved: () => void;
}) {
  if (!mine || !(mine.connects_ping || mine.wallet)) return null;
  const { wallet } = mine;
  return (
    <section
      data-testid="wallet"
      aria-labelledby="wallet"
      className="rounded-md border border-border bg-card p-4 text-sm"
    >
      <h2 id="wallet" className="font-medium">
        Send to my own wallet
      </h2>
      <p className="mt-1 text-muted-foreground">
        {wallet
          ? `Your ${wallet.ping ? "Ping " : ""}wallet that ends in ${lastFour(wallet.address)} is connected.${
              wallet.usable ? "" : ` For your safety a new wallet waits until ${formatWhen(wallet.usable_at)} before it is used.`
            } Nothing can be taken from it.`
          : "Your tokens are kept for you here. If you have Ping, you can connect its wallet too."}
      </p>
      <PingWallet mine={mine} onChange={set} here="/customer/billing" />
      {wallet ? (
        <SendToWallet workspace={workspace} person={person} wallet={wallet} network={mine.network} available={available} moved={moved} />
      ) : null}
    </section>
  );
}
