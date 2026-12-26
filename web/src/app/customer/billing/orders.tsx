"use client";

import * as React from "react";
import Link from "next/link";

import { Button } from "@/components/ui/button";
import { formatGrid, formatPrice } from "@/lib/grid";
import { phonesOf } from "@/lib/phones";
import { cn } from "@/lib/utils";
import { giveUp, onItsWay, type State, type TopUp } from "./shop";
import { minutes, USES } from "./words";

const NAMES: Record<State, string> = {
  waiting: "Not paid yet",
  checking: "Being confirmed",
  added: "In your balance",
  taken_back: "Taken back",
  expired: "Not paid in time",
  given_up: "Cancelled",
  help: "We look at it",
  closed: "Closed",
};

export const nameOf = (t: TopUp) => NAMES[t.state] ?? NAMES.help;

/** Somebody still has to do something about it: its buyer, Ping or one of us. */
export const isOpen = (t: TopUp) => onItsWay(t) || nameOf(t) === NAMES.help;

const positive = (amount: string) => BigInt(amount) > 0n;

/**
 * The order that this person is busy with. That he is back from the page of Ping says nothing
 * about it: this shows how far it is, and changes by itself.
 */
export function Current({
  workspace,
  top,
  sure,
  has,
  pays,
  worth,
  changed,
}: {
  workspace: string;
  top: TopUp;
  /** Nobody has paid it, while it waits for its money. Else we are still looking. */
  sure: boolean;
  /** What he has with this order in it, or null while that is not read yet. */
  has: bigint | null;
  /** And what of it pays for phones and builds. */
  pays: bigint | null;
  /** How many minutes an amount of tokens is, 0 when nobody can say it. */
  worth: (amount: bigint) => bigint;
  changed: (canceled: boolean) => void;
}) {
  const checking = top.state === "checking";
  // How long he has looked at it, in seconds.
  const [waited, setWaited] = React.useState(0);
  React.useEffect(() => {
    if (!checking) return;
    const from = Date.now();
    const timer = setInterval(() => setWaited(Math.floor((Date.now() - from) / 1000)), 1_000);
    return () => clearInterval(timer);
  }, [checking, top.id]);

  const done = top.state === "added";
  // It comes near the end and never reaches it by itself: only the answer does that.
  const part = done ? 100 : Math.round(33 + 60 * (1 - Math.exp(-waited / 20)));
  const enough = pays === null ? 0n : worth(pays);
  return (
    <section
      aria-labelledby="returned"
      data-testid="returned"
      data-state={top.state}
      className={cn("space-y-3 rounded-md border bg-card p-4", done ? "border-success" : "border-primary")}
    >
      <h2 id="returned" aria-live="polite" className="text-lg font-semibold">
        {checking
          ? "Your payment is being confirmed"
          : done
            ? `${formatGrid(top.added)} were added.${has === null ? "" : ` You have ${formatGrid(String(has))}.`}`
            : top.state === "waiting"
              ? NAMES.waiting
              : `${formatGrid(top.amount)}: ${nameOf(top)}`}
      </h2>
      {checking || done ? (
        <>
          <div
            role="progressbar"
            aria-label="From your order to your balance"
            aria-valuenow={part}
            aria-valuemin={0}
            aria-valuemax={100}
            className="h-2 overflow-hidden rounded-full bg-muted"
          >
            <div
              className={cn("h-full rounded-full transition-[width] duration-1000", done ? "bg-success" : "bg-primary")}
              style={{ width: `${part}%` }}
            />
          </div>
          <ol className="flex justify-between gap-2 text-xs text-muted-foreground">
            <li>Ordered</li>
            <li className={cn(checking && "font-medium text-foreground")}>
              {checking ? "Confirming the payment" : "Payment confirmed"}
            </li>
            <li className={cn(done && "font-medium text-foreground")}>In your balance</li>
          </ol>
        </>
      ) : null}
      <div className="space-y-3 text-sm">
        {checking ? (
          <p>
            {waited >= 60
              ? "It takes longer than usual. Your tokens come by themselves, also when you close this page. Please do not pay for it a second time."
              : `${formatGrid(top.amount)} are here in a moment. This page changes by itself.`}
          </p>
        ) : top.state === "waiting" ? (
          <>
            <p role="status">
              {sure
                ? `We have no payment for ${formatGrid(top.amount)} for ${formatPrice(top.price, top.currency)} yet. If you have just paid, this changes by itself in a moment.`
                : "One moment: we are looking whether your payment is here. If you have paid, please do not pay again."}
            </p>
            <NotPaid workspace={workspace} top={top} sure={sure} changed={changed} />
          </>
        ) : done ? (
          <>
            <p>
              {enough > 0n ? `${pays === has ? "That is" : `${formatGrid(String(pays))} of them pay for phones and builds:`} enough for ${minutes(enough)} of ${USES}.` : null} <Notes top={top} />
            </p>
            <Button asChild className="w-full sm:w-auto">
              <Link href={phonesOf(workspace)}>Open a phone</Link>
            </Button>
          </>
        ) : (
          <p>
            <About top={top} />
          </p>
        )}
      </div>
    </section>
  );
}

/** An order that waits for its money, also after a payment that has failed: go on, or give it up. */
export function NotPaid({
  workspace,
  top,
  sure,
  changed,
}: {
  workspace: string;
  top: TopUp;
  /** Nobody has paid it. Else the way to the payment is shut. */
  sure: boolean;
  changed: (canceled: boolean) => void;
}) {
  const [busy, setBusy] = React.useState(false);
  const [failed, setFailed] = React.useState(false);
  if (!top.pay_at) {
    return (
      <p>
        The time to pay is over. If you have paid just before, the tokens come by themselves. If not, just buy again.
      </p>
    );
  }
  async function cancel() {
    if (busy) return;
    setBusy(true);
    setFailed(false);
    try {
      changed(await giveUp(workspace, top.id));
    } catch {
      setFailed(true);
    } finally {
      setBusy(false);
    }
  }
  return (
    <div className="space-y-3">
      {top.expires_at ? <TimeLeft from={top.created_at} until={top.expires_at} /> : null}
      <div className="flex flex-col gap-2 sm:flex-row">
        <Button asChild>
          {/* Without its address it leads nowhere, also not in a new tab, and keeps its place and the focus. */}
          <a
            href={sure ? top.pay_at : undefined}
            role="link"
            tabIndex={0}
            aria-disabled={!sure}
            className="aria-disabled:pointer-events-none aria-disabled:opacity-50"
          >
            Continue to the payment
          </a>
        </Button>
        <Button type="button" variant="outline" aria-disabled={busy} onClick={cancel}>
          {busy ? "One moment…" : "Cancel this order"}
        </Button>
      </div>
      <p role="alert" className={failed ? "font-medium text-foreground" : "sr-only"}>
        {failed ? "The order could not be cancelled right now, and nothing has changed. Try again in a moment." : ""}
      </p>
    </div>
  );
}

/** How much of the time to pay is left. */
function TimeLeft({ from, until }: { from: string; until: string }) {
  const [now, setNow] = React.useState(() => Date.now());
  React.useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 10_000);
    return () => clearInterval(timer);
  }, []);
  const end = Date.parse(until);
  const all = Math.max(end - Date.parse(from), 1);
  const left = Math.min(Math.max(end - now, 0), all);
  const words = minutes(Math.ceil(left / 60_000));
  return (
    <div className="space-y-1 text-xs text-muted-foreground">
      <p>{words} left to pay</p>
      <div
        role="progressbar"
        aria-label="Time left to pay"
        aria-valuenow={Math.round((left / all) * 100)}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuetext={words}
        className="h-1 overflow-hidden rounded-full bg-muted"
      >
        <div className="h-full rounded-full bg-primary" style={{ width: `${(left / all) * 100}%` }} />
      </div>
    </div>
  );
}

/** What was not usual about tokens that came in. */
export function Notes({ top: t }: { top: TopUp }) {
  return (
    <>
      {t.late ? " Your payment came after its time, and it counts all the same." : null}
      {t.twice ? " You have paid more than once, so you have got the tokens for each payment." : null}
      {positive(t.taken_back) ? ` ${formatGrid(t.taken_back)} were taken out again, for you got that money back.` : null}
      {t.test ? " It was a test payment: nobody was charged." : null}
    </>
  );
}

/** What has become of an order, and what its buyer can do now. */
export function About({ top: t }: { top: TopUp }) {
  switch (t.state) {
    case "waiting":
      return null; // NotPaid says it
    case "checking":
      return (
        <>
          Your payment is on its way to us. The tokens come by themselves, also when this page is closed. Please do not pay
          for it again.
        </>
      );
    case "added":
      return (
        <>
          {formatGrid(t.added)} were added to your balance.
          <Notes top={t} />
        </>
      );
    case "taken_back":
      return (
        <>
          You got your money back, so {formatGrid(t.taken_back)} were taken out of your balance. If you do not know why,
          write to us with the number {t.id}.
        </>
      );
    case "expired":
      return (
        <>
          No payment came in time, so nothing was added. You can buy again. If you have paid this one after all, do
          not pay again: the tokens come by themselves.
        </>
      );
    case "given_up":
      return <>You cancelled it before it was paid. Nothing was charged.</>;
    case "closed":
      return (
        <>We have looked at it and closed it without tokens. If you do not know why, write to us with the number {t.id}.</>
      );
    default:
      return (
        <>
          {t.wrong
            ? "Another amount than the price has arrived. One of us looks at it: you get the tokens for it, or the money back."
            : "Something about this payment is not as it should be, and one of us looks at it. Your money is not lost."}{" "}
          Please do not pay again. If it takes long, write to us with the number {t.id}.
        </>
      );
  }
}
