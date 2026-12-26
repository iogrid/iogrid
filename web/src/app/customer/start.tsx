"use client";

import * as React from "react";
import Link from "next/link";

import { Button } from "@/components/ui/button";
import { formatGrid } from "@/lib/grid";
import { billingOf, listPhones, phonesOf, type Phone } from "@/lib/phones";
import { missing, pricePerMinute, sumNow, total, useOpens, useWallet } from "@/lib/wallet";
import { enoughFor } from "./billing/words";

const count = (n: number) => `${n} ${n === 1 ? "phone" : "phones"}`;

/** What somebody comes for: his phones, and the tokens he has for them. */
export function Start({ workspace }: { workspace: string }) {
  const read = useWallet();
  const { balance, loading } = read;
  const sum = sumNow(read);
  const [phones, setPhones] = React.useState<Phone[] | null | undefined>(undefined);
  React.useEffect(() => {
    listPhones(workspace)
      .then((r) => setPhones(r.phones.filter((p) => p.state !== "deleted")))
      .catch(() => setPhones(null)); // the way to them is still there
  }, [workspace]);

  const has = balance ? total(balance) : 0n;
  const price = balance ? pricePerMinute(balance) : 0n;
  const opens = useOpens(workspace, balance);
  const buys = balance !== null && !opens;
  const begins = has === sum.all || sum.usable ? "Enough" : `${formatGrid(String(has))} of them pay for phones and builds: enough`;
  const run = phones?.filter((p) => p.state === "running").length ?? 0;
  return (
    <section data-testid="start" className="space-y-4 rounded-md border border-border bg-card p-4">
      <div className="grid gap-4 sm:grid-cols-2">
        <div>
          <h2 className="text-sm font-medium">My phones</h2>
          <p data-testid="phones" className="mt-1 text-2xl font-semibold">
            {phones === undefined ? "…" : phones === null ? "Phones in your browser" : phones.length ? count(phones.length) : "No phone yet"}
          </p>
          <p className="mt-1 text-sm text-muted-foreground">
            {phones?.length
              ? run
                ? `${count(run)} open now.`
                : "None is open now, so no minutes are counted."
              : "An iPhone or an Android phone with your app, here in your browser."}
          </p>
        </div>
        <div>
          <h2 className="text-sm font-medium">Your tokens</h2>
          <p data-testid="tokens" className="mt-1 text-2xl font-semibold tabular-nums">
            {sum.all === null ? "…" : formatGrid(String(sum.all))}
          </p>
          <p role={sum.all === null && !loading ? "status" : undefined} className="mt-1 text-sm text-muted-foreground">
            {sum.all === null
              ? loading
                ? null
                : missing(sum)
              : ((has > 0n && balance && enoughFor(has, price, balance.now, begins)) || "You pay for phones and builds with tokens.")}
          </p>
        </div>
      </div>
      <div className="flex flex-wrap items-center gap-x-6 gap-y-3">
        <Button asChild className="w-full sm:w-auto">
          {buys ? <Link href={billingOf(workspace)}>Buy tokens</Link> : <Link href={phonesOf(workspace)}>Open a phone</Link>}
        </Button>
        <Link className="text-sm font-medium underline underline-offset-4" href={buys ? phonesOf(workspace) : billingOf(workspace)}>
          {buys ? "See my phones" : "Tokens and payments"}
        </Link>
      </div>
    </section>
  );
}
