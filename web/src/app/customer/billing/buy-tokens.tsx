"use client";

import * as React from "react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { ApiError, browserApi } from "@/lib/api";
import { formatGrid, formatPrice } from "@/lib/grid";
import { cn } from "@/lib/utils";
import { onItsWay, PATH, type Shop, something, type State, type TopUp } from "./shop";

const NAMES: Record<State, string> = {
  waiting: "Not paid yet",
  checking: "Being confirmed",
  added: "In your balance",
  taken_back: "Taken back",
  expired: "Not paid in time",
  given_up: "Given up",
  help: "We look at it",
  closed: "Closed",
};

const day = (iso: string) =>
  new Date(iso).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });
const hour = (iso: string) => new Date(iso).toLocaleTimeString(undefined, { timeStyle: "short" });

/** The same amount as often as the units say. */
const times = (unit: string, units: number) => (BigInt(unit) * BigInt(units)).toString();

const positive = (amount: string) => BigInt(amount) > 0n;

/**
 * Buys tokens: how many is the buyer's choice, the price is ours, and how he pays is up to
 * the page of Ping. Where this installation sells nothing, or the person is no owner or
 * admin, there is nothing to see.
 */
export function BuyTokens({
  workspace,
  shop,
  failed,
  again,
}: {
  workspace: string;
  shop: Shop | null;
  failed: boolean;
  again: () => void;
}) {
  if (!failed && !(shop && something(shop))) return null;
  return (
    <section
      id="buy"
      aria-labelledby="buy-tokens"
      data-testid="buy-tokens"
      className="scroll-mt-4 space-y-4 rounded-md border border-border bg-card p-4"
    >
      <h2 id="buy-tokens" className="text-sm font-medium">
        Buy tokens
      </h2>
      {shop?.sells ? <Order key={workspace} workspace={workspace} shop={shop} ordered={again} /> : null}
      {shop?.broken ? (
        <p className="text-sm">
          Tokens cannot be bought right now, for something is wrong with our connection to Ping. We know about it. What you
          have paid already is not lost: it comes as soon as the connection is back. Please do not pay again.
        </p>
      ) : null}
      {shop?.topups.length ? <TopUps list={shop.topups} /> : null}
      <p role="status" className={failed ? "text-xs text-muted-foreground" : "sr-only"}>
        {failed ? "Your purchases cannot be read right now. Nothing is lost, and this page keeps trying." : ""}
      </p>
    </section>
  );
}

function Order({ workspace, shop, ordered }: { workspace: string; shop: Shop; ordered: () => void }) {
  // Kept until there is an answer: a second press, or one more try after a lost
  // connection, is the same purchase.
  const [id, setId] = React.useState(() => crypto.randomUUID());
  const [text, setText] = React.useState("50");
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState("");

  const units = Number(text);
  const right = /^\d+$/.test(text.trim()) && units >= shop.min_units && units <= shop.max_units;
  const least = formatGrid(times(shop.unit, shop.min_units));
  const most = formatGrid(times(shop.unit, shop.max_units));
  const amount = right ? formatGrid(times(shop.unit, units)) : "";
  const price = right ? formatPrice(units * shop.unit_price, shop.currency) : "";

  async function buy(e: React.FormEvent) {
    e.preventDefault();
    if (busy) return;
    if (!right) {
      setError(`Choose a whole number, from ${least} to ${most}. You can buy as often as you like.`);
      return;
    }
    setBusy(true);
    setError("");
    try {
      const top = await browserApi().post<TopUp>(PATH, { id, workspace_id: workspace, units });
      setId(crypto.randomUUID());
      ordered();
      if (top.pay_at) window.location.assign(top.pay_at);
    } catch (e) {
      if (!(e instanceof ApiError) || e.status >= 500) {
        setError("There is no answer right now. Nothing was charged. Try again in a moment: it stays one purchase.");
        return;
      }
      setId(crypto.randomUUID()); // that one is over: the next press is a new one
      ordered();
      setError(
        e.code === "other_content"
          ? "Your last try has arrived after all, with the number that stood here then. It is in the list below."
          : `${e.message}.`.replace(/\.\.$/, "."),
      );
    } finally {
      // Also when the page of Ping opens: the browser may bring this one back as it was.
      setBusy(false);
    }
  }

  return (
    <form onSubmit={buy} noValidate className="space-y-4 text-sm">
      <div className="space-y-2">
        <label htmlFor="tokens" className="block">
          How many GRID? Any whole number from {shop.min_units.toLocaleString("en-US")} to{" "}
          {shop.max_units.toLocaleString("en-US")}
        </label>
        <div className="flex flex-wrap gap-2">
          {[10, 50, 200]
            .filter((n) => n >= shop.min_units && n <= shop.max_units)
            .map((n) => (
              <Button
                key={n}
                type="button"
                variant="outline"
                aria-pressed={units === n}
                className={cn("min-w-16 flex-1 sm:flex-none", units === n && "border-primary ring-1 ring-primary")}
                onClick={() => {
                  setText(String(n));
                  setError("");
                }}
              >
                {n} GRID
              </Button>
            ))}
          <Input
            id="tokens"
            inputMode="numeric"
            autoComplete="off"
            value={text}
            onChange={(e) => {
              setText(e.target.value);
              setError("");
            }}
            aria-invalid={error !== "" && !right}
            aria-describedby="tokens-sum tokens-error"
            className="w-full text-base sm:w-28"
          />
        </div>
        <p id="tokens-sum" aria-live="polite" className="min-h-5 text-muted-foreground">
          {right ? (
            <>
              <strong className="font-medium text-foreground">
                {amount} for {price}
              </strong>
              , enough for {(units * shop.unit_minutes).toLocaleString("en-US")} minutes of iPhone builds.
            </>
          ) : null}
        </p>
      </div>
      <p id="tokens-error" role="alert" className={error ? "font-medium text-foreground" : "sr-only"}>
        {error}
      </p>
      <Button type="submit" size="lg" aria-disabled={busy} className="w-full sm:w-auto">
        {busy ? "One moment…" : right ? `Pay ${price}` : "Pay"}
      </Button>
      <p className="text-xs text-muted-foreground">
        The page of our partner Ping opens. You choose there how you pay, and then you come back here by yourself.
      </p>
    </form>
  );
}

/**
 * The purchase that its buyer has just come back from. That he is back says nothing about it:
 * this shows how far it is, and changes by itself.
 */
export function Returned({ top }: { top: TopUp }) {
  const way = onItsWay(top);
  // How long he has looked at it, in seconds.
  const [waited, setWaited] = React.useState(0);
  React.useEffect(() => {
    if (!way) return;
    const from = Date.now();
    const timer = setInterval(() => setWaited(Math.floor((Date.now() - from) / 1000)), 1_000);
    return () => clearInterval(timer);
  }, [way, top.id]);

  const done = top.state === "added";
  // It comes near the end and never reaches it by itself: only the answer does that.
  const part = done ? 100 : Math.round(33 + 60 * (1 - Math.exp(-waited / 20)));
  const long = waited >= 60;
  return (
    <section
      aria-labelledby="returned"
      data-testid="returned"
      data-state={top.state}
      className={cn("space-y-3 rounded-md border bg-card p-4", done ? "border-success" : "border-primary")}
    >
      <h2 id="returned" aria-live="polite" className="text-lg font-semibold">
        {way
          ? "Your payment is being confirmed"
          : done
            ? `${formatGrid(top.added)} are in your balance`
            : `${formatGrid(top.amount)}: ${NAMES[top.state] ?? NAMES.help}`}
      </h2>
      {way || done ? (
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
            <li className={cn(way && "font-medium text-foreground")}>{way ? "Confirming the payment" : "Payment confirmed"}</li>
            <li className={cn(done && "font-medium text-foreground")}>In your balance</li>
          </ol>
        </>
      ) : null}
      <div className="space-y-2 text-sm">
        {way ? (
          <>
            <p>
              {long
                ? "It takes longer than usual. If you have paid, your tokens come by themselves, also when you close this page. Please do not pay for it a second time."
                : `If you have paid, ${formatGrid(top.amount)} are here in a moment. This page changes by itself.`}
            </p>
            {top.state === "waiting" ? <NotPaidYet top={top} /> : null}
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

/** Also after a payment that has failed: it is the same one, and it stays open. */
function NotPaidYet({ top }: { top: TopUp }) {
  if (!top.pay_at) return <p>The time to pay for this one is over. If you have not paid, buy again below.</p>;
  return (
    <p>
      You have not paid yet, or it did not work?{" "}
      <a href={top.pay_at} className="font-medium underline underline-offset-4">
        Continue to the payment
      </a>
      {top.expires_at ? ` It stays open until ${hour(top.expires_at)}.` : ""}
    </p>
  );
}

function TopUps({ list }: { list: TopUp[] }) {
  return (
    <div>
      <h3 id="purchases" className="text-sm font-medium">
        Your purchases
      </h3>
      <ul
        aria-labelledby="purchases"
        aria-live="polite"
        className="mt-2 divide-y divide-border rounded-md border border-border"
      >
        {list.map((t) => (
          <li key={t.id} data-testid="top-up" data-state={t.state} className="space-y-1 p-3 text-sm">
            <div className="flex flex-wrap items-baseline justify-between gap-x-4">
              <span>
                <span className="font-medium">{formatGrid(t.amount)}</span> for {formatPrice(t.price, t.currency)}
              </span>
              <strong className="font-medium">{NAMES[t.state] ?? NAMES.help}</strong>
            </div>
            <p className="text-xs text-muted-foreground">
              <time dateTime={t.created_at}>{day(t.created_at)}</time>. <About top={t} />
            </p>
            {t.state === "waiting" && t.pay_at && t.expires_at ? <TimeLeft top={t} until={t.expires_at} /> : null}
          </li>
        ))}
      </ul>
    </div>
  );
}

/** How much of the time to pay is left. */
function TimeLeft({ top, until }: { top: TopUp; until: string }) {
  const [now, setNow] = React.useState(() => Date.now());
  React.useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 10_000);
    return () => clearInterval(timer);
  }, []);
  const end = Date.parse(until);
  const all = Math.max(end - Date.parse(top.created_at), 1);
  const left = Math.min(Math.max(end - now, 0), all);
  const minutes = Math.ceil(left / 60_000);
  return (
    <div
      role="progressbar"
      aria-label="Time left to pay"
      aria-valuenow={Math.round((left / all) * 100)}
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuetext={`${minutes} ${minutes === 1 ? "minute" : "minutes"}`}
      className="h-1 overflow-hidden rounded-full bg-muted"
    >
      <div className="h-full rounded-full bg-primary" style={{ width: `${(left / all) * 100}%` }} />
    </div>
  );
}

/** What has become of a purchase, and what its buyer can do now. */
function About({ top: t }: { top: TopUp }) {
  switch (t.state) {
    case "waiting":
      return t.pay_at ? (
        <>
          <a href={t.pay_at} className="font-medium text-foreground underline underline-offset-4">
            Continue to the payment
          </a>
          {t.expires_at ? `, open until ${hour(t.expires_at)}.` : null} Nothing was charged so far.
        </>
      ) : (
        <>The time to pay is over. If you have paid just before, the tokens come by themselves.</>
      );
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
          {t.late ? " Your payment came after its time, and it counts all the same." : null}
          {t.twice ? " You have paid more than once, so you have got the tokens for each payment." : null}
          {positive(t.taken_back) ? ` ${formatGrid(t.taken_back)} were taken out again, for you got that money back.` : null}
          {t.test ? " It was a test payment: nobody was charged." : null}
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
          No payment came in time, so nothing was added. You can buy again above. If you have paid this one after all, do not
          pay again: the tokens come by themselves.
        </>
      );
    case "given_up":
      return <>This purchase was given up before it was paid. Nothing was charged. You can buy again above.</>;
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
