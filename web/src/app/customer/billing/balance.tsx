"use client";

import * as React from "react";
import Link from "next/link";

import { Button } from "@/components/ui/button";
import { formatWhen } from "@/lib/format";
import { formatGrid } from "@/lib/grid";
import { goes } from "@/lib/home/keep";
import { howLong, LITTLE, phonesOf } from "@/lib/phones";
import type { BalanceLine, OwnerEarnings, OwnerWallet } from "@/lib/types";
import { missing, pricePerMinute, sumOf, total, useOpens, WALLET_PAGE, type Wallet } from "@/lib/wallet";
import { enoughFor } from "./words";

/**
 * What somebody has, all in one number, and what it is made of. Then for how long it is enough, and what
 * is held for what runs now. The hold ends when the machine has given back the phone, up to a minute
 * after the phone itself: so the words have to be right with a phone and without one.
 */
export function Balance({
  workspace,
  read,
  mine,
  sells,
  label,
}: {
  workspace: string;
  read: Wallet;
  /** The wallet that he is paid to. */
  mine?: OwnerWallet | null;
  sells: boolean;
  /** What the page of Ping calls this balance. */
  label?: string;
}) {
  const { balance, failed, earnings, again } = read;
  const opens = useOpens(workspace, balance);
  const sum = sumOf(read);
  const earned = <Earned sum={sum.earned} coming={sum.coming} usable={sum.usable} earnings={earnings} mine={mine} again={again} />;
  if (!balance) {
    return (
      <section
        data-testid="balance"
        className="space-y-3 rounded-md border border-border bg-card p-4 text-sm text-muted-foreground"
        role={failed ? "alert" : "status"}
      >
        {failed ? (
          <>
            <p className="text-foreground">Your balance cannot be read right now. Your tokens are not lost.</p>
            {sum.earned ? <ul className="border-y border-border text-foreground">{earned}</ul> : null}
            <Button variant="outline" onClick={again}>
              Try again
            </Button>
          </>
        ) : (
          "Loading your balance…"
        )}
      </section>
    );
  }
  const { books, now } = balance;
  const has = total(balance);
  const held = has - BigInt((now ?? books).available); // what runs now can still use it
  const price = pricePerMinute(balance);
  /** For how many minutes what runs now can go on. Undefined: nobody can say it. */
  const lasts = now?.minutes?.open !== undefined ? BigInt(now.minutes.open) : price > 0n ? has / price : undefined;
  const frozen = books.frozen || now?.frozen;
  const buys = sells && !frozen;
  const from = whereFrom(books.lines);
  const bought = from !== undefined || sum.bought !== 0n;
  // Then the number above is another one than what he can use.
  const apart = sum.earned === null || (sum.earned !== undefined && sum.earned > 0n && !sum.usable);
  return (
    <section
      data-testid="balance"
      aria-labelledby="balance"
      className="space-y-4 rounded-md border border-border bg-card p-4"
    >
      <div className="flex flex-wrap items-end justify-between gap-4">
        <div>
          <h2 id="balance" className="text-sm font-medium">
            Your tokens
          </h2>
          {sum.all === null ? (
            <p className="mt-1 max-w-prose text-sm">{missing(sum)}</p>
          ) : (
            <p data-testid="available" className="mt-1 text-3xl font-semibold tabular-nums">
              {formatGrid(String(sum.all))}
            </p>
          )}
          <p className="mt-1 text-sm text-muted-foreground">
            {!bought && sum.all === 0n
              ? "There are no tokens here yet."
              : has < 0n
                ? "A payment was given back after its tokens were used. The next tokens you buy fill this up first."
                : !apart
                  ? enoughFor(has, price, now)
                  : null}
          </p>
          {label ? (
            <p data-testid="sign" className="mt-1 text-xs text-muted-foreground">
              {label}
            </p>
          ) : null}
        </div>
        {opens ? (
          <Button asChild className="w-full sm:w-auto">
            <Link href={phonesOf(workspace)}>Open a phone</Link>
          </Button>
        ) : buys ? (
          <Button asChild className="w-full sm:w-auto">
            <a href="#buy">Buy tokens</a>
          </Button>
        ) : null}
      </div>
      {bought || sum.earned !== undefined ? (
        <ul aria-label="What it is made of" className="divide-y divide-border border-t border-border">
          {bought ? (
            <Part name={sum.earned === null ? "In your balance" : (from ?? "Bought")} amount={sum.bought}>
              {apart && has > 0n ? enoughFor(has, price, now, "For phones and builds: enough") : null}
            </Part>
          ) : null}
          {earned}
        </ul>
      ) : null}
      {!read.own && earnings && hasEarned(read) ? (
        <p data-testid="elsewhere" className="text-sm">
          What you earned with your Mac is yours alone, so it is not in the wallet of this workspace.{" "}
          <Link href={WALLET_PAGE} className="font-medium underline underline-offset-4">
            See your own wallet
          </Link>
        </p>
      ) : null}
      {held > 0n ? (
        <p data-testid="held" className="text-sm">
          <strong className="font-medium">{formatGrid(String(held))}</strong> of them are set aside for a phone or a build. They
          are still yours: only its minutes are taken off, and the rest is free again up to a minute after it ends.
          {now ? null : " Its minutes are not taken off yet: they cannot be read right now."}
        </p>
      ) : null}
      {frozen ? (
        <p role="alert" className="rounded-md border border-warning p-3 text-sm">
          These tokens cannot be used right now. Write to us, and we tell you why.
        </p>
      ) : held > 0n && lasts !== undefined && lasts < LITTLE ? (
        <p role="status" data-testid="low" className="rounded-md border border-warning p-3 text-sm">
          {lasts <= 0n
            ? `Your tokens ${apart ? "for phones " : ""}are nearly used up.`
            : `Your tokens ${apart ? "for phones " : ""}are enough for ${howLong(lasts)} more.`}{" "}
          A phone is paused when they are used up, and goes on when you have bought more.
          {buys ? (
            <>
              {" "}
              <a href="#buy" className="font-medium underline underline-offset-4">
                Buy tokens
              </a>
            </>
          ) : null}
        </p>
      ) : null}
      <p role="status" className={failed ? "text-xs text-muted-foreground" : "sr-only"}>
        {failed ? "These numbers are not the newest: there is no answer right now. This page keeps trying." : ""}
      </p>
    </section>
  );
}

/** Something of his is in his own wallet, or on its way there. */
function hasEarned(read: Pick<Wallet, "balance" | "earnings" | "own">): boolean {
  const { earned, coming } = sumOf({ ...read, own: true });
  return !!earned || coming > 0n;
}

/** What came into the balance, by its newest lines. Undefined: nothing that they know of. */
function whereFrom(lines: BalanceLine[]): string | undefined {
  const bought = lines.some((l) => l.kind === "topup");
  const given = lines.some((l) => l.kind === "grant");
  if (bought && given) return "Bought and given";
  return given ? "Given by ioGrid" : bought ? "Bought" : undefined;
}

function Part({ name, amount, children }: { name: string; amount: bigint | null; children: React.ReactNode }) {
  return (
    <li data-testid="part" className="py-3 text-sm">
      <p className="flex items-baseline justify-between gap-4">
        <span className="font-medium">{name}</span>
        <span className="shrink-0 font-medium tabular-nums">
          {amount === null ? "Not known right now" : formatGrid(String(amount))}
        </span>
      </p>
      {children ? <div className="mt-1 max-w-prose space-y-1 text-muted-foreground">{children}</div> : null}
    </li>
  );
}

function Earned({
  sum,
  coming,
  usable,
  earnings,
  mine,
  again,
}: {
  sum: bigint | null | undefined;
  /** Earned too, and not in the balance yet. */
  coming: bigint;
  usable: boolean;
  earnings: OwnerEarnings | null;
  mine?: OwnerWallet | null;
  again: () => void;
}) {
  if (sum === undefined) return null;
  if (sum === null || !earnings) return <Part name="Earned with your Mac" amount={null}>{null}</Part>;
  const { waiting, payable, in_payout: leaves, paid, held } = earnings;
  return (
    <Part name="Earned with your Mac" amount={sum}>
      {usable && sum > 0n ? <p>They pay for phones and builds, like bought ones.</p> : null}
      {!usable && sum + coming > 0n ? (
        <p>
          {coming > 0n ? `${formatGrid(String(coming))} more are not paid out yet. ` : ""}
          {whereTo(earnings, mine)} They do not pay for phones and builds{earnings.goes_to ? "" : " yet"}.
        </p>
      ) : null}
      {usable && waiting.amount !== "0" ? (
        <p>{formatGrid(waiting.amount)} more are on their way. They wait a little first, in case a customer gets his money back.</p>
      ) : null}
      {usable && payable.amount !== "0" ? (
        <p>
          {formatGrid(payable.amount)} more are not in your balance yet. They come by themselves; if that takes more than an hour, we are looking at the
          Mac they come from.
        </p>
      ) : null}
      {leaves.amount !== "0" ? <p>{formatGrid(leaves.amount)} more are on their way to your own wallet.</p> : null}
      {paid.amount !== "0" ? <p>{formatGrid(paid.amount)} more have arrived in your own wallet, so they are not in the sum.</p> : null}
      {held.amount !== "0" ? (
        <p>{formatGrid(held.amount)} more are held back while an account is looked at. They are not in the sum.</p>
      ) : null}
      <p>
        <Link href="/balance/earned" className="font-medium text-foreground underline underline-offset-4">
          See each build and phone
        </Link>
      </p>
      {earnings.goes_to && mine?.wallet ? <Choice now={earnings.goes_to} again={again} /> : null}
    </Part>
  );
}

/** Whoever has a wallet of his own chooses where what he earns goes from now on. */
function Choice({ now, again }: { now: "balance" | "wallet"; again: () => void }) {
  const [state, setState] = React.useState<"" | "busy" | "failed">("");
  const choose = async () => {
    setState("busy");
    try {
      await goes(now === "wallet" ? "balance" : "wallet");
      setState("");
      again();
    } catch {
      setState("failed");
    }
  };
  return (
    <div className="space-y-1 pt-1">
      <Button variant="outline" size="sm" disabled={state === "busy"} onClick={choose}>
        {now === "wallet" ? "Use what I earn for phones and builds" : "Pay out what I earn next to my own wallet"}
      </Button>
      {state === "failed" ? <p role="alert">That did not work. Please try again.</p> : null}
    </div>
  );
}

/** What becomes of earned tokens, as his wallet is now. */
function whereTo({ paying_out: open }: OwnerEarnings, mine?: OwnerWallet | null): string {
  if (!open) return "They wait here for you until paying out opens.";
  if (!mine) return "They are paid out to your own wallet.";
  if (!mine.wallet) return "They wait here for you. Connect your own wallet, and they are paid out to it by themselves.";
  if (!mine.wallet.usable) return `They are paid out to your own wallet by themselves, from ${formatWhen(mine.wallet.usable_at)} on.`;
  return `They are paid out to your own wallet by themselves, as soon as there is ${formatGrid(open.from)} or more.`;
}
