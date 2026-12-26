"use client";

import * as React from "react";

import { WALLET } from "@/components/wallet/ping-wallet";
import { WorkspaceNotice } from "@/components/dashboard/workspace-notice";
import type { OwnerWallet } from "@/lib/types";
import { useFresh } from "@/lib/use-while-seen";
import { useWorkspace } from "@/lib/use-workspace";
import { Balance, pricePerMinute, total, useBalance } from "./balance";
import { BuyTokens } from "./buy-tokens";
import { History } from "./history";
import { Current } from "./orders";
import { beside, booked, cameIn, isAhead, onItsWay, useShop } from "./shop";
import { Wallet } from "./wallet";

/** The tokens of a workspace: what is there, how to buy more, and what became of them. */
export function Billing() {
  const { id: workspace, error } = useWorkspace();
  if (!workspace) return <WorkspaceNotice error={error} />;
  return <Tokens key={workspace} workspace={workspace} />;
}

function Tokens({ workspace }: { workspace: string }) {
  const { shop, back, failed, sure, again } = useShop(workspace);
  // The order that was cancelled on this page. The answer to that press is newer than the list.
  const [cancelled, setCancelled] = React.useState("");
  const notice = React.useRef<HTMLParagraphElement>(null);
  React.useEffect(() => {
    if (cancelled) notice.current?.focus(); // the button that he pressed is gone
  }, [cancelled]);

  const orders = shop?.topups ?? [];
  // Changes when a purchase has come into the balance, or has gone out of it again.
  const moved = orders.map(cameIn).join();
  const read = useBalance(workspace, moved);
  const { balance } = read;
  const lines = balance?.books.lines;
  const topups = orders
    .map((t) => (t.id === cancelled && t.state === "waiting" ? { ...t, state: "given_up" as const } : t))
    .map((t) => beside(t, balance, read.failed));
  const ahead = orders.some((t) => isAhead(t, lines));
  React.useEffect(() => {
    if (ahead) again(); // the rest of what there is to say about that payment
  }, [ahead, again]);
  const wallet = useFresh<OwnerWallet>(WALLET);

  // He is busy with his newest order, and with no older one: what became of that is in the list.
  const newest = topups[0];
  const busy = newest && (onItsWay(newest) || newest.id === back || newest.id === cancelled) ? newest : undefined;
  const gone = topups.some((t) => t.id === cancelled && t.state === "given_up") || busy?.state === "given_up";
  const current = busy?.state === "given_up" ? undefined : busy;

  const changed = (id: string, canceled: boolean) => {
    if (canceled) setCancelled(id);
    again();
  };
  const price = balance ? pricePerMinute(balance) : 0n;
  return (
    <div className="space-y-6">
      <p
        ref={notice}
        tabIndex={-1}
        role="status"
        className={gone ? "rounded-md border border-border bg-card p-4 text-sm" : "sr-only"}
      >
        {gone ? "The order is cancelled. Nothing was charged." : ""}
      </p>
      {current ? (
        <Current
          key={current.id}
          workspace={workspace}
          top={current}
          sure={sure}
          has={balance && (balance.moved === moved || String(booked(current, lines)) === current.added) ? total(balance) : null}
          worth={(amount) => (price > 0n && amount > 0n ? amount / price : 0n)}
          changed={(yes) => changed(current.id, yes)}
        />
      ) : null}
      <Balance workspace={workspace} read={read} sells={shop?.sells ?? false} label={shop?.sells ? shop.label : undefined} />
      <BuyTokens
        workspace={workspace}
        shop={shop}
        failed={failed}
        ordered={() => {
          setCancelled("");
          again();
        }}
      />
      <Wallet
        mine={wallet.value}
        set={wallet.set}
        workspace={workspace}
        available={balance?.books.available}
        moved={read.again}
      />
      <History
        workspace={workspace}
        topups={topups}
        lines={lines ?? []}
        network={wallet.value?.network}
        runs={balance?.now?.runs}
        shown={current?.id}
        sure={sure}
        changed={changed}
      />
    </div>
  );
}
