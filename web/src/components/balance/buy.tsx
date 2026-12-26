"use client";

import * as React from "react";
import Link from "next/link";
import type { Route } from "next";

import { WorkspaceNotice } from "@/components/dashboard/workspace-notice";
import { atMost, Button, Decide, Foot, Head, short } from "@/design";
import { ApiError, browserApi } from "@/lib/api";
import { formatPrice } from "@/lib/grid";
import { useCameBack } from "@/lib/pay-and-open";
import { howLong } from "@/lib/phones";
import { useLate } from "@/lib/use-late";
import { useWorkspace, useWorkspaceLink } from "@/lib/use-workspace";
import { isStopped, sumOf, useWallet } from "@/lib/wallet";
import { isOpen, onItsWay, PATH, useShop, type Shop, type TopUp } from "./shop";

/** After so long without a key we say what is wrong with a number. */
const TYPED = 600;
/** The amounts with a button of their own, in whole GRID, and the one that stands there at first. */
const AMOUNTS = [25, 50, 100, 250];
const FIRST = 100;

/** "1,000" and "1 000" are a thousand. "10.5" and "1,5" are no whole number: null. */
export function whole(text: string): number | null {
  const t = text.trim();
  if (!/^\d+$/.test(t) && !/^\d{1,3}([,\s'’]\d{3})+$/.test(t)) return null;
  return Number(t.replace(/\D/g, ""));
}

const plain = (n: number) => n.toLocaleString("en-US");

/** What is wrong with a number, or nothing. */
function wrong(text: string, shop: Shop): string {
  const units = whole(text);
  if (units === null) return `Write a number from ${plain(shop.min_units)} to ${plain(shop.max_units)}.`;
  if (units < shop.min_units) return `From ${plain(shop.min_units)} GRID on.`;
  if (units > shop.max_units) return `${plain(shop.max_units)} GRID at a time. You can buy as often as you like.`;
  return "";
}

/** How many, what it costs, what he has then: and one button that leads to Ping's page. */
export function Buy({ units }: { units?: number }) {
  const { id, error } = useWorkspace();
  const link = useWorkspaceLink();
  return (
    <main id="page" tabIndex={-1} className="io has-bar has-decide outline-none">
      <Head title="Buy GRID" back={{ href: link("/balance"), word: "Balance" }}>
        {id ? <Shelf key={id} workspace={id} units={units} /> : error ? <WorkspaceNotice error={error} /> : <p className="soft">One moment.</p>}
      </Head>
      <Foot />
    </main>
  );
}

function Shelf({ workspace, units }: { workspace: string; units?: number }) {
  const { shop, failed, again } = useShop(workspace);
  const late = useLate(!shop && !failed);
  const link = useWorkspaceLink();
  const { balance } = useWallet();
  const open = shop?.topups.find((t) => t.state === "waiting");
  const checking = shop?.topups.find((t) => t.state === "checking");
  // What is still open and neither of both is looked at by one of us, also when the answer to the press said so.
  const looked = shop?.topups.find((t) => isOpen(t) && !onItsWay(t));
  const order = open ?? checking ?? looked;
  return (
    <div data-testid="buy-tokens" style={{ marginTop: "1.75rem" }}>
      {order ? (
        <p role="status" className="key" data-testid="open-order" style={{ marginBottom: 20 }}>
          {open
            ? `You have an order of ${short(BigInt(order.amount))} GRID that is not paid yet.`
            : checking
              ? `Your payment for ${short(BigInt(order.amount))} GRID is on its way.`
              : `One of us looks at your order of ${short(BigInt(order.amount))} GRID. Do not pay for it again.`}{" "}
          <Link href={link("/balance") as Route}>See it</Link>
        </p>
      ) : null}
      {shop && balance && isStopped(balance) ? (
        // Nobody pays for what he cannot use.
        <p role="status" className="lead">
          Your GRID cannot be used right now, and more of them could not be used either. So nothing is sold here until that is
          over. <Link href={"/help" as Route}>Write to us</Link>, and we tell you why.
        </p>
      ) : shop?.sells ? (
        <Order workspace={workspace} shop={shop} first={units} ordered={again} />
      ) : shop?.broken ? (
        <p role="status" className="lead">
          GRID cannot be bought right now, for something is wrong with our connection to Ping. We know about it. What you have
          paid already is not lost: it comes as soon as the connection is back. Do not pay a second time.
        </p>
      ) : shop ? (
        <p className="lead">There is nothing to buy here. Only whoever looks after this balance can buy for it.</p>
      ) : !failed ? (
        <p role="status" className="soft">
          {late ? "We cannot reach ioGrid. We try again by ourselves." : "One moment."}
        </p>
      ) : null}
      <p role="status" className={failed ? "soft" : "vh"}>
        {failed ? "Your purchases cannot be read right now. Nothing is lost, and this page keeps trying." : ""}
      </p>
    </div>
  );
}

function Order({ workspace, shop, first, ordered }: { workspace: string; shop: Shop; first?: number; ordered: () => void }) {
  // Kept until there is an answer: a second press, or one more try after a lost
  // connection, is the same purchase.
  const [id, setId] = React.useState(() => crypto.randomUUID());
  const [text, setText] = React.useState(() => String(Math.min(Math.max(first ?? FIRST, shop.min_units), shop.max_units)));
  const [busy, setBusy] = React.useState(false);
  useCameBack(() => setBusy(false));
  // What our service said about the last press.
  const [error, setError] = React.useState("");
  // What is wrong with the number is said when he has stopped typing, not at his first key.
  const [told, setTold] = React.useState(false);
  // How often he has gone on with a mistake: he hears and sees it each time.
  const [asked, ask] = React.useReducer((n: number) => n + 1, 0);
  const field = React.useRef<HTMLInputElement>(null);
  const has = sumOf(useWallet()).all;

  const mistake = wrong(text, shop);
  React.useEffect(() => {
    if (told || !text.trim()) return;
    const timer = setTimeout(() => setTold(true), TYPED);
    return () => clearTimeout(timer);
  }, [told, text]);
  const units = mistake ? 0 : (whole(text) ?? 0);
  const price = units ? formatPrice(units * shop.unit_price, shop.currency) : "";
  const says = told ? mistake : "";
  const then = has === null || !units ? undefined : has + BigInt(shop.unit) * BigInt(units);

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
      ask();
      field.current?.focus();
      field.current?.select();
      return;
    }
    setBusy(true);
    setError("");
    try {
      const top = await browserApi().post<TopUp>(PATH, { id, workspace_id: workspace, units });
      setId(crypto.randomUUID());
      ordered();
      if (!top.pay_at) return setBusy(false);
      // Busy until he has left: while the page of Ping loads, one more press would be a second order.
      window.location.assign(top.pay_at);
    } catch (e) {
      setBusy(false);
      if (!(e instanceof ApiError) || e.status >= 500) {
        setError("There is no answer right now. Nothing was charged. Try again in a moment: it stays one purchase.");
        return;
      }
      setId(crypto.randomUUID()); // that one is over: the next press is a new one
      ordered();
      setError(
        e.code === "other_content"
          ? "Your last try has arrived after all, with the number that stood here then. You find it on the page Balance."
          : `${e.message}.`.replace(/\.\.$/, "."),
      );
    }
  }

  return (
    <form onSubmit={buy} noValidate className="two" style={{ marginTop: 0 }}>
      <div>
        <label className="buyn" htmlFor="tokens">
          <span className="vh">
            How many GRID, {plain(shop.min_units)} to {plain(shop.max_units)}
          </span>
          <input
            ref={field}
            id="tokens"
            className="num"
            inputMode="numeric"
            autoComplete="off"
            maxLength={String(shop.max_units).length + 1}
            value={text}
            onChange={(e) => write(e.target.value)}
            style={{ "--d": Math.max(1, text.length) } as React.CSSProperties}
            aria-invalid={says !== ""}
            aria-describedby="tokens-sum"
          />
          <span className="gu" aria-hidden="true">
            GRID
          </span>
        </label>
        <p key={asked} id="tokens-sum" role={says && asked ? "alert" : "status"} className={says ? "h3 no" : "h3"} data-asked={(says && asked) || undefined}>
          {says || price || " "}
        </p>
        <div className="chips" style={{ marginTop: "1.25rem" }}>
          {AMOUNTS.filter((n) => n >= shop.min_units && n <= shop.max_units).map((n) => (
            <Button key={n} look="line" small aria-pressed={units === n} aria-label={`${n} GRID`} onClick={() => write(String(n))}>
              {n}
            </Button>
          ))}
        </div>
      </div>
      <div className="card">
        {units && shop.unit_minutes > 0 ? (
          <p>
            Enough for at least <b>{howLong(BigInt(units * shop.unit_minutes))}</b> with a phone.
          </p>
        ) : null}
        <p className="soft" style={{ marginTop: 8 }}>
          {then !== undefined ? (
            <>
              Then you have <b className="num">{atMost(then)} GRID</b>. They
            </>
          ) : (
            "Your GRID"
          )}{" "}
          are here as soon as it is paid.
        </p>
        <Decide
          has={has === null ? undefined : `You have ${atMost(has)}`}
          then={then === undefined ? undefined : `then ${atMost(then)} GRID`}
        >
          <p role="alert" className={error ? "mistake" : "vh"}>
            {error}
          </p>
          <Button type="submit" wide busy={busy}>
            {busy ? "One moment." : price ? `Pay ${price}` : "Pay"}
          </Button>
        </Decide>
        <p className="small" style={{ marginTop: 12 }}>
          Ping is our payment service. It takes your card, and you come back by yourself.
          {shop.label ? ` Its page says: ${shop.label}.` : ""}
          {shop.test ? <span data-testid="only-a-test"> Today it is a test: no real money moves.</span> : null}
        </p>
      </div>
    </form>
  );
}
