"use client";

import Link from "next/link";
import { WalletMinimal } from "lucide-react";

import { formatGrid } from "@/lib/grid";
import { useWorkspaceLink } from "@/lib/use-workspace";
import { sumOf, useWallet, WALLET_PAGE } from "@/lib/wallet";

/** What somebody has, at the top of every page, and the way to all of it. A number that is not sure is not shown. */
export function WalletLink() {
  const read = useWallet();
  const link = useWorkspaceLink();
  const { all } = sumOf(read);
  // Rounded down to a thousandth: it is a narrow place, and the page has the rest.
  const has = all === null || read.failed ? "" : formatGrid(String(all - (all % 1_000_000n)));
  return (
    <Link
      href={link(WALLET_PAGE)}
      data-testid="wallet-link"
      aria-label={has ? `Wallet ${has}` : undefined}
      className="inline-flex h-9 items-center gap-2 whitespace-nowrap rounded-md border border-border bg-card px-3 text-sm font-medium tabular-nums text-foreground transition-colors hover:bg-muted"
    >
      <WalletMinimal className="h-4 w-4 shrink-0 text-primary-600" aria-hidden />
      <span className={has ? "sr-only sm:not-sr-only" : undefined}>Wallet </span>
      {has}
    </Link>
  );
}
