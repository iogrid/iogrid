"use client";

import * as React from "react";

import { WALLET } from "@/components/wallet/ping-wallet";
import { WorkspaceNotice } from "@/components/dashboard/workspace-notice";
import { BUILDS } from "@/lib/earnings";
import type { EarningBuildsPage, OwnerWallet } from "@/lib/types";
import { useFresh } from "@/lib/use-while-seen";
import { useWorkspace } from "@/lib/use-workspace";
import { pricePerMinute, sumOf, total, useWallet } from "@/lib/wallet";
import { Balance } from "./balance";
import { BuyTokens } from "./buy-tokens";
import { History } from "./history";
import { Current } from "./orders";
import { beside, booked, cameIn, isAhead, onItsWay, useShop } from "./shop";
import { Wallet } from "./wallet";

/**
 * The wallet: what somebody has, how to buy more, how to send it to a wallet of his own, and what became
 * of it. `person`: the id of whoever is signed in.
 */
export function Billing({ person }: { person?: string }) {
  const { id: workspace, error } = useWorkspace();
  if (!workspace) return <WorkspaceNotice error={error} />;
  return <Tokens key={workspace} workspace={workspace} person={person} />;
}

function Tokens({ workspace, person }: { workspace: string; person?: string }) {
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
  const read = useWallet();
  const { balance, setMoved } = read;
  React.useEffect(() => setMoved(moved), [setMoved, moved]);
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
  const sum = sumOf(read);
  const counted = balance && (balance.moved === moved || (current && String(booked(current, lines)) === current.added));
  const lists = {
    workspace,
    topups,
    lines: lines ?? [],
    network: wallet.value?.network,
    runs: balance?.now?.runs,
    shown: current?.id,
    sure,
    changed,
  };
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
          sure={sure.has(current.id)}
          has={counted ? sum.all : null}
          pays={counted ? total(balance) : null}
          worth={(amount) => (price > 0n && amount > 0n ? amount / price : 0n)}
          changed={(yes) => changed(current.id, yes)}
        />
      ) : null}
      <Balance
        workspace={workspace}
        read={read}
        mine={wallet.value}
        sells={shop?.sells ?? false}
        label={shop?.sells ? shop.label : undefined}
      />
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
        person={person}
        available={balance?.books.available}
        moved={read.again}
      />
      {read.loading || sum.earned === undefined ? <History {...lists} /> : <BothHistories {...lists} payouts={read.earnings?.payouts} />}
    </div>
  );
}

/** With what he has earned: only whoever has earned something asks for it. */
function BothHistories(lists: React.ComponentProps<typeof History>) {
  const { value, failed } = useFresh<EarningBuildsPage>(BUILDS);
  return <History {...lists} earned={value ?? undefined} silent={failed && !value} />;
}
