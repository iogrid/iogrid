"use client";

import Link from "next/link";

import { formatGrid } from "@/lib/grid";
import { useWorkspaceLink } from "@/lib/use-workspace";
import { missing, sumNow, useWallet, WALLET_PAGE, WalletProvider } from "@/lib/wallet";

/** The first thing on the home page for whoever is signed in: who he is here, what he has, and how to get more. */
export function MyAccount({ name }: { name: string }) {
  const link = useWorkspaceLink();
  return (
    <section aria-label="Your account" className="border-b border-neutral-200 bg-neutral-50">
      <div className="container-page flex flex-wrap items-center justify-between gap-x-6 gap-y-3 py-4">
        <div className="min-w-0">
          <p className="break-words text-sm text-neutral-700">Signed in as {name}</p>
          <div role="status" className="text-sm text-neutral-700">
            <WalletProvider>
              <Tokens href={link(WALLET_PAGE)} />
            </WalletProvider>
          </div>
        </div>
        <Link href={link("/balance/buy")} prefetch={false} className="btn-primary">
          Buy tokens
        </Link>
      </div>
    </section>
  );
}

function Tokens({ href }: { href: string }) {
  const read = useWallet();
  const sum = sumNow(read);
  if (read.loading) return "Loading your balance…";
  if (sum.all === null) return missing(sum);
  return (
    <Link
      href={href}
      prefetch={false}
      aria-label={`Your wallet: ${formatGrid(String(sum.all))}`}
      className="text-lg font-semibold tabular-nums text-neutral-900 underline underline-offset-4"
    >
      {formatGrid(String(sum.all))}
    </Link>
  );
}
