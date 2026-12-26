"use client";

import * as React from "react";
import { TriangleAlert } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { PHONE_IS_CHEAPER } from "@/content/products";
import { ApiError, browserApi } from "@/lib/api";
import { formatGrid, formatPrice } from "@/lib/grid";
import { cn } from "@/lib/utils";
import { PATH, type Shop, type TopUp } from "./shop";
import { atLeast, minutes, times, USES } from "./words";

/** After so long without a key we say what is wrong with a number. */
const TYPED = 600;
/** The amounts with a button of their own, in whole GRID. */
const AMOUNTS = [50, 100, 250, 500];
const SUGGESTED = 250;

/** "1,000" and "1 000" are a thousand. "10.5" and "1,5" are no whole number: null. */
export function whole(text: string): number | null {
  const t = text.trim();
  if (!/^\d+$/.test(t) && !/^\d{1,3}([,\s'’]\d{3})+$/.test(t)) return null;
  return Number(t.replace(/\D/g, ""));
}

/** What is wrong with a number, or nothing. */
function wrong(text: string, shop: Shop): string {
  const units = whole(text);
  const least = formatGrid(times(shop.unit, shop.min_units));
  const most = formatGrid(times(shop.unit, shop.max_units));
  if (!text.trim()) return `Write how many GRID you want, from ${least} to ${most}.`;
  if (units === null) return "Write a whole number, like 50.";
  if (units < shop.min_units) return `The least is ${least}.`;
  if (units > shop.max_units) return `The most at a time is ${most}. You can buy as often as you like.`;
  return "";
}

/**
 * Buys tokens: how many is the buyer's choice, the price is ours, and how he pays is up to
 * the page of Ping. Where this installation sells nothing, or the person is no owner or
 * admin, there is nothing to see.
 */
export function BuyTokens({
  workspace,
  shop,
  failed,
  ordered,
}: {
  workspace: string;
  shop: Shop | null;
  failed: boolean;
  /** Something about the orders is new. */
  ordered: () => void;
}) {
  if (!failed && !shop?.sells && !shop?.broken) return null;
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
      {shop?.sells ? <Order workspace={workspace} shop={shop} ordered={ordered} /> : null}
      {shop?.broken ? (
        <p className="text-sm">
          Tokens cannot be bought right now, for something is wrong with our connection to Ping. We know about it. What you
          have paid already is not lost: it comes as soon as the connection is back. Please do not pay again.
        </p>
      ) : null}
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
  // Nothing is chosen for him, not even the amount we suggest.
  const [text, setText] = React.useState("");
  const [busy, setBusy] = React.useState(false);
  // What our service said about the last press.
  const [error, setError] = React.useState("");
  // What is wrong with the number is said when he has stopped typing, not at his first key.
  const [told, setTold] = React.useState(false);
  const field = React.useRef<HTMLInputElement>(null);

  const mistake = wrong(text, shop);
  React.useEffect(() => {
    if (told || !text.trim()) return;
    const timer = setTimeout(() => setTold(true), TYPED);
    return () => clearTimeout(timer);
  }, [told, text]);
  const units = mistake ? 0 : (whole(text) ?? 0);
  const price = units ? formatPrice(units * shop.unit_price, shop.currency) : "";
  const says = told ? mistake : "";

  function write(value: string) {
    setText(value);
    setTold(false);
    setError("");
  }

  async function buy(e: React.FormEvent) {
    e.preventDefault();
    if (busy) return;
    if (mistake) {
      setTold(true);
      field.current?.focus();
      return;
    }
    setBusy(true);
    setError("");
    try {
      const top = await browserApi().post<TopUp>(PATH, { id, workspace_id: workspace, units });
      setId(crypto.randomUUID());
      write("");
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
          ? "Your last try has arrived after all, with the number that stood here then. You find it on this page."
          : `${e.message}.`.replace(/\.\.$/, "."),
      );
    } finally {
      // Also when the page of Ping opens: the browser may bring this one back as it was.
      setBusy(false);
    }
  }

  return (
    <form onSubmit={buy} noValidate className="space-y-4 text-sm">
      {shop.unit_minutes > 0 ? (
        <p>
          GRID is what you pay with at ioGrid: {formatGrid(shop.unit)} is {minutes(shop.unit_minutes)} of {USES}.{" "}
          {PHONE_IS_CHEAPER}
        </p>
      ) : null}
      <div className="space-y-2">
        <label htmlFor="tokens" className="block">
          How many GRID? Any whole number from {shop.min_units.toLocaleString("en-US")} to{" "}
          {shop.max_units.toLocaleString("en-US")}
        </label>
        <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
          {AMOUNTS.filter((n) => n >= shop.min_units && n <= shop.max_units).map((n) => (
            <Button
              key={n}
              type="button"
              variant="outline"
              aria-pressed={units === n}
              className={cn("h-auto flex-col gap-0.5 py-2", units === n && "border-primary ring-1 ring-primary")}
              onClick={() => write(String(n))}
            >
              <span>{n} GRID</span>{" "}
              <span className="text-xs font-normal text-muted-foreground">
                {formatPrice(n * shop.unit_price, shop.currency)}
                {n === SUGGESTED ? ", suggested" : ""}
              </span>
            </Button>
          ))}
        </div>
        <Input
          ref={field}
          id="tokens"
          inputMode="numeric"
          autoComplete="off"
          placeholder="Another number"
          value={text}
          onChange={(e) => write(e.target.value)}
          aria-invalid={says !== ""}
          aria-describedby="tokens-error tokens-sum"
          className={cn("w-full text-base sm:w-44", says && "border-destructive ring-1 ring-destructive")}
        />
        <p id="tokens-error" role="alert" className={says ? "flex items-center gap-2 font-medium" : "sr-only"}>
          {says ? (
            <>
              <TriangleAlert aria-hidden="true" className="size-4 shrink-0 text-destructive" />
              {says}
            </>
          ) : null}
        </p>
        <p id="tokens-sum" aria-live="polite" className="min-h-5 text-muted-foreground">
          {units ? (
            <>
              <strong className="font-medium text-foreground">
                {formatGrid(times(shop.unit, units))} for {price}
              </strong>
              {shop.unit_minutes > 0 ? `, enough for ${atLeast(units * shop.unit_minutes)}` : ""}.
            </>
          ) : null}
        </p>
      </div>
      {shop.test ? (
        <p data-testid="only-a-test" className="rounded-md border border-warning p-3 font-medium">
          This is a test: no real money moves.
        </p>
      ) : null}
      <p role="alert" className={error ? "font-medium" : "sr-only"}>
        {error}
      </p>
      <Button type="submit" size="lg" aria-disabled={busy} className="w-full sm:w-auto">
        {busy ? "One moment…" : price ? `Pay ${price}` : "Pay"}
      </Button>
      <p className="text-xs text-muted-foreground">
        The page of our partner Ping opens. {shop.label ? `Ping's page will say: ${shop.label}. ` : ""}You choose there how you pay, and then
        you come back here by yourself.
      </p>
    </form>
  );
}
