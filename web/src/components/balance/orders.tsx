"use client";

import * as React from "react";

import { atMost, Button, ButtonLink, Progress, short, Steps } from "@/design";
import { phonesOf } from "@/lib/phones";
import { giveUp, isOver, nameOf, type TopUp } from "./shop";
import { dollars, many, whenOf } from "./words";

const grid = (nano: string) => `${short(BigInt(nano))} GRID`;

/** The way of a payment, for whoever comes back from Ping's page. */
const WAY = ["Paid at Ping", "On its way to you", "In your balance"];

/** Seconds since this was first seen, while `on`. */
function useWaited(on: boolean): number {
  const [waited, setWaited] = React.useState(0);
  React.useEffect(() => {
    if (!on) return;
    const from = Date.now();
    const timer = setInterval(() => setWaited(Math.floor((Date.now() - from) / 1000)), 1_000);
    return () => clearInterval(timer);
  }, [on]);
  return waited;
}

interface OrderProps {
  workspace: string;
  top: TopUp;
  /** Nobody has paid it, while it waits for its money. Else we are still looking. */
  sure: boolean;
  changed: (canceled: boolean) => void;
}

/** An order whose time has run out while somebody may be paying it. */
const OVER = "Time is over for this order.";

function Over({ top, ordered }: { top: TopUp; ordered?: boolean }) {
  return (
    <>
      {grid(top.amount)}, {dollars(top.price, top.currency)}
      {ordered ? `, ordered ${whenOf(top.created_at)}` : null}. If you have paid it after all, do not pay again: your GRID come by
      themselves.
    </>
  );
}

/** It has said what there is to say. */
const Close = ({ top, close }: { top: TopUp; close: () => void }) => (
  <p style={{ marginTop: 14 }}>
    <Button look="line" small about={`the order of ${grid(top.amount)}`} onClick={close}>
      Close
    </Button>
  </p>
);

/**
 * The order that somebody is busy with. That he is back from Ping's page says nothing about it: this shows
 * how far it is, and changes by itself.
 */
export function Current({
  workspace,
  top,
  sure,
  has,
  changed,
  close,
}: OrderProps & { /** With this order in it. */ has: bigint | null; close: () => void }) {
  const checking = top.state === "checking";
  const over = isOver(top);
  const waited = useWaited(checking);
  const done = top.state === "added";
  const amount = grid(top.amount);
  const about = checking ? (
    waited >= 60 ? (
      "It takes longer than the usual minute. It cannot get lost: they come by themselves, also when you leave this page. Do not pay a second time."
    ) : (
      "About a minute. You may leave this page."
    )
  ) : done ? (
    <>
      {has === null ? null : `You have ${atMost(has)} GRID.`}
      <Notes top={top} />
    </>
  ) : over ? (
    <Over top={top} />
  ) : top.state === "waiting" ? (
    sure ? (
      `We have no payment for ${amount}, ${dollars(top.price, top.currency)}, yet. If you have just paid, this changes by itself in a moment.`
    ) : (
      "One moment: we are looking whether your payment is here. If you have paid, do not pay again."
    )
  ) : (
    <About top={top} />
  );
  return (
    <section className="card payc" aria-labelledby="returned" data-testid="returned" data-state={top.state}>
      <div>
        <div role="status">
          <h2 id="returned">
            {checking
              ? `${amount} are on their way.`
              : done
                ? `${grid(top.added)} are here.`
                : over
                  ? OVER
                  : top.state === "waiting"
                    ? "Not paid yet"
                    : `${amount}: ${nameOf(top)}`}
          </h2>
          <p className="soft" style={{ marginTop: 8 }}>
            {about}
          </p>
        </div>
        {over ? (
          <Close top={top} close={close} />
        ) : top.state === "waiting" ? (
          <NotPaid workspace={workspace} top={top} sure={sure} changed={changed} />
        ) : null}
      </div>
      {checking || done ? <Steps steps={WAY} now={done ? WAY.length : 1} /> : null}
      {done ? (
        <ButtonLink look="line" small href={phonesOf(workspace)}>
          Open a phone
        </ButtonLink>
      ) : null}
    </section>
  );
}

/** An order that waits for its money, also after a payment that has failed: go on, or give it up. */
function NotPaid({ workspace, top, sure, changed }: OrderProps) {
  const [busy, setBusy] = React.useState(false);
  const [failed, setFailed] = React.useState(false);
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
    <>
      {top.expires_at ? <TimeLeft from={top.created_at} until={top.expires_at} /> : null}
      <div className="row" style={{ marginTop: 16 }}>
        {/* Without its address it leads nowhere, also not in a new tab, and keeps its place and the focus. */}
        <a className="btn" href={sure ? top.pay_at : undefined} role="link" tabIndex={0} aria-disabled={!sure || !top.pay_at}>
          Continue to the payment
        </a>
        <Button look="word" busy={busy} onClick={cancel}>
          Cancel this order
        </Button>
      </div>
      {top.pay_at ? null : <p className="soft small">It cannot be paid right now. We look again by ourselves.</p>}
      <p role="alert" className={failed ? "mistake" : "vh"}>
        {failed ? "The order could not be cancelled right now, and nothing has changed. Try again in a moment." : ""}
      </p>
    </>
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
  const words = many(Math.ceil(left / 60_000), "minute");
  return (
    <div style={{ marginTop: 14 }}>
      <p className="small">{words} left to pay</p>
      <Progress label="Time left to pay" value={(100 * left) / all} />
    </div>
  );
}

/** What was not usual about a payment that came in. */
export function Notes({ top: t }: { top: TopUp }) {
  return (
    <>
      {t.late ? " Your payment came after its time, and it counts all the same." : null}
      {t.twice ? " You have paid more than once, so you have got the GRID of each payment." : null}
      {BigInt(t.taken_back) > 0n ? ` ${grid(t.taken_back)} were taken out again, for you got that money back.` : null}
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
      return <>Your payment is on its way to us. Your GRID come by themselves. Do not pay for them again.</>;
    case "added":
      return (
        <>
          {grid(t.added)} went into your balance.
          <Notes top={t} />
        </>
      );
    case "taken_back":
      return (
        <>
          You got your money back, so {grid(t.taken_back)} were taken out of your balance. If you do not know why, write to
          us with the number {t.id}.
        </>
      );
    case "expired":
      return (
        <>
          No payment came in time, so nothing was added. You can buy again. If you have paid this one after all, do not pay
          again: your GRID come by themselves.
        </>
      );
    case "given_up":
      return <>You cancelled it before it was paid. Nothing was charged.</>;
    case "closed":
      return (
        <>We have looked at it and closed it, and nothing was added. If you do not know why, write to us with the number {t.id}.</>
      );
    default:
      return (
        <>
          {t.wrong
            ? "Another amount than the price has arrived. One of us looks at it: you get your GRID for it, or the money back."
            : "Something about this payment is not as it should be, and one of us looks at it. Your money is not lost."}{" "}
          Do not pay again. If it takes long, write to us with the number {t.id}.
        </>
      );
  }
}

/** The other orders that somebody still has to do something about, and those whose time has just run out. */
export function OpenOrders({
  workspace,
  topups,
  sure,
  changed,
  close,
}: {
  workspace: string;
  topups: TopUp[];
  sure: ReadonlySet<string>;
  changed: (id: string, canceled: boolean) => void;
  close: (id: string) => void;
}) {
  return topups.map((top) => (
    <section
      key={top.id}
      className="card payc"
      aria-label={`${grid(top.amount)}, ${dollars(top.price, top.currency)}`}
      data-testid="top-up"
      data-state={top.state}
    >
      <div>
        <h2 className="h3">
          {isOver(top) ? OVER : `${grid(top.amount)}, ${dollars(top.price, top.currency)}: ${nameOf(top)}`}
        </h2>
        <p role="status" className="soft" style={{ marginTop: 6 }}>
          {isOver(top) ? <Over top={top} ordered /> : `Ordered ${whenOf(top.created_at)}. `}
          {isOver(top) ? null : top.state !== "waiting" ? (
            <About top={top} />
          ) : sure.has(top.id) ? (
            "We have no payment for it yet."
          ) : (
            "One moment: we are looking whether it is paid already."
          )}
        </p>
        {isOver(top) ? (
          <Close top={top} close={() => close(top.id)} />
        ) : top.state === "waiting" ? (
          <NotPaid workspace={workspace} top={top} sure={sure.has(top.id)} changed={(yes) => changed(top.id, yes)} />
        ) : null}
      </div>
    </section>
  ));
}
