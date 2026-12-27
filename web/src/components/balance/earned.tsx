"use client";

import * as React from "react";
import { Button, ButtonLink, Fit, Row, Rows, Section } from "@/design";
import { countOf, grid, loadBuilds, stateOf, type Which } from "@/lib/earnings";
import { clock, when } from "@/lib/phones";
import { NOTHING_RUNS, runningNow } from "@/lib/running";
import { transactionUrl } from "@/lib/solana/explorer";
import type {
  EarningBuild,
  EarningBuildsPage,
  EarningState,
  EarningSum,
  OwnerEarnings,
  OwnerPayout,
  OwnerWallet,
  ProviderDashboard,
} from "@/lib/types";
import { useLate } from "@/lib/use-late";
import { LIVE_MS, useFresh, useWhileSeen } from "@/lib/use-while-seen";
import { EarnedWallet } from "./earned-wallet";
import { dayOf, many, whenOf } from "./words";

/**
 * What the Macs of the owner earned, order by order, and where his share of each is now. The sum
 * that he can use stands on /balance; here is why it is that much.
 */
export function Earned() {
  // What runs is a guess of the next booking: it is asked more often, and it goes when it is old.
  const macs = useFresh<ProviderDashboard>("/api/v1/provide/dashboard", LIVE_MS);
  const { value: sums, failed, ask } = useFresh<OwnerEarnings>("/api/v1/provide/earnings");
  const mine = useFresh<OwnerWallet>("/api/v1/provide/earnings/wallet");
  const [which, setWhich] = React.useState<Which>({});
  const list = React.useRef<HTMLDivElement>(null);

  // "My wallet" leads here from the balance and from the mails, so it is here for everybody.
  const wallet = (
    <EarnedWallet
      mine={mine.value}
      failed={mine.failed}
      goesTo={sums?.goes_to}
      onChange={(now) => {
        mine.set(now);
        ask(); // where it goes from now on may be another place
      }}
    />
  );
  const none = macs.value?.has_provider === false;
  if (none && (sums ? sums.earned.builds === 0 : failed)) {
    return (
      <>
        <section className="sec">
          <p className="lead">None of your computers is connected, so nothing is earned here yet.</p>
          <div className="row" style={{ marginTop: 20 }}>
            <ButtonLink href="/macs/new">Add a computer</ButtonLink>
          </div>
        </section>
        {wallet}
      </>
    );
  }
  const live = runningNow((!macs.failed && macs.value?.running) || NOTHING_RUNS, sums?.share);
  return (
    <>
      <section className="sec" data-testid="earned">
        {sums?.stopped ? (
          <p role="alert" className="needs bad">
            Payouts to you are stopped while we look at your account. What you earned stays recorded.
          </p>
        ) : null}
        <Sums sums={sums} failed={failed} mine={mine.value} />
        <p role="status" className={live ? "soft" : "vh"} style={{ marginTop: 14 }}>
          {live}
        </p>
      </section>

      {wallet}

      {sums && sums.payouts.length > 0 ? (
        <Transfers
          payouts={sums.payouts}
          network={sums.network}
          onBuilds={(payout) => {
            setWhich({ payout });
            list.current?.focus();
          }}
        />
      ) : null}

      <div ref={list} tabIndex={-1} className="outline-none">
        <Orders key={which.payout ?? which.state ?? "all"} which={which} onWhich={setWhich} network={sums?.network} />
      </div>
    </>
  );
}

const nano = (sum?: EarningSum) => (sum ? BigInt(sum.amount) : 0n);

/** One large number, and below it only the places where something of it is. */
function Sums({ sums, failed, mine }: { sums: OwnerEarnings | null; failed: boolean; mine: OwnerWallet | null }) {
  const late = useLate(!sums && !failed);
  if (!sums) {
    return (
      <>
        <p className="eqn">
          <span className="num">–</span>
          <span className="lb">GRID earned so far</span>
        </p>
        <p role="status" className="soft">
          {failed || late
            ? "What your computers earned does not answer right now. Nothing of it is lost, and we ask again by ourselves."
            : "One moment."}
        </p>
      </>
    );
  }
  const test = sums.network !== "mainnet-beta";
  return (
    <>
      <p className="eqn">
        <Fit nano={BigInt(sums.earned.amount)} />
        <span className="lb">GRID earned so far{sums.earned.builds > 0 ? `, by ${countOf(sums.earned.builds)}` : ""}</span>
      </p>
      <p className="soft" style={{ marginTop: 10, maxWidth: "62ch" }}>
        You get {sums.share} % of what is paid for the work of your computer. What you order yourself earns
        nothing there. {whenPaid(sums, mine)}
        {test ? " Test money: it pays here, and is not real money yet." : ""}
      </p>
      <Places sums={sums} mine={mine} />
    </>
  );
}

function Places({ sums, mine }: { sums: OwnerEarnings; mine: OwnerWallet | null }) {
  const here = sums.goes_to === "balance";
  const next = sums.next_payable_at ? ` The next is ready ${when(sums.next_payable_at)}.` : "";
  const places: { name: string; sum?: EarningSum; why: string }[] = [
    { name: "It waits a little", sum: sums.waiting, why: `In case somebody gets their money back.${next}` },
    { name: here ? "Not in your balance yet" : "Not in your wallet yet", sum: sums.payable, why: whatComes(sums, mine) },
    { name: "On its way to your wallet", sum: sums.in_payout, why: "It leaves us right now." },
    { name: "Came into your balance", sum: sums.credited, why: "There it pays for phones and builds." },
    { name: "Came into your wallet", sum: sums.paid, why: "What is in your wallet is yours alone." },
    { name: "Held back", sum: sums.held, why: "Until we have looked at the account." },
  ];
  const some = places.filter((p) => nano(p.sum) > 0n);
  if (some.length === 0) return null;
  return (
    <div style={{ marginTop: 22 }}>
      <Rows label="Where it is now">
        {some.map((p) => (
          <Row key={p.name} title={p.name} more={`${countOf(p.sum!.builds)}. ${p.why}`}>
            <span className="amt num">{grid(p.sum!.amount)}</span>
          </Row>
        ))}
      </Rows>
    </div>
  );
}

/** When he is paid, as his wallet is now. */
function whenPaid({ paying_out: rule, goes_to: to, stopped }: OwnerEarnings, mine: OwnerWallet | null): string {
  if (stopped) return "";
  if (to === "balance") return "It comes into your balance by itself, after a while.";
  if (!rule) return "It is kept for you here: paying out is not open yet.";
  const often = `about every ${spell(rule.every_seconds)}, as soon as there is ${grid(rule.from)} or more`;
  if (mine && !mine.wallet) return `Connect a wallet below. Then it comes to you by itself, ${often}.`;
  if (mine?.wallet && !mine.wallet.usable) {
    return `Your new wallet is used from ${whenOf(mine.wallet.usable_at)} on, and nothing is sent before. Then ${often}.`;
  }
  return `It comes to your wallet by itself, ${often}.`;
}

/** What has to happen before the part that nobody waits for any more is his. */
function whatComes(sums: OwnerEarnings, mine: OwnerWallet | null): string {
  if (sums.goes_to === "balance") {
    return sums.stopped
      ? "Not while we look at your account."
      : "It comes by itself. If that takes more than an hour, we are looking at the Mac it comes from.";
  }
  if (!sums.paying_out) return "As soon as paying out opens.";
  if (sums.stopped) return "Not while your payouts are stopped.";
  if (mine && !mine.wallet) return "As soon as you have a wallet.";
  if (mine?.wallet && !mine.wallet.usable) return `From ${whenOf(mine.wallet.usable_at)} on, to your new wallet.`;
  if (BigInt(sums.payable.amount) < BigInt(sums.paying_out.from)) {
    return `Less than ${grid(sums.paying_out.from)}: it comes with what you earn next.`;
  }
  return "It comes by itself.";
}

function Transfers({
  payouts,
  network,
  onBuilds,
}: {
  payouts: OwnerPayout[];
  network: string;
  onBuilds: (payout: string) => void;
}) {
  return (
    <Section title="What was sent to your wallet">
      <Rows label="What was sent to your wallet">
        {payouts.map((p) => (
          <Row
            key={p.id}
            title={
              <>
                {whenOf(p.paid_at ?? p.created_at)}: <span className="num">{grid(p.amount)}</span>
              </>
            }
            more={
              p.returned_at
                ? `It did not arrive${p.return_reason ? `: ${p.return_reason}` : ""}. It is sent once more.`
                : p.signature
                  ? `In the wallet that ends in ${p.wallet.slice(-4)}.`
                  : `On its way to the wallet that ends in ${p.wallet.slice(-4)}.`
            }
          >
            <span className="row">
              <Button look="word" small onClick={() => onBuilds(p.id)}>
                {countOf(p.builds)}
              </Button>
              {p.signature && !p.returned_at ? <See signature={p.signature} network={network} /> : null}
            </span>
          </Row>
        ))}
      </Rows>
      {payouts.some((p) => p.signature) && network !== "mainnet-beta" ? (
        <p className="soft small" style={{ marginTop: 12 }}>
          Your wallet may not list this test money by its name yet. It is there all the same.
        </p>
      ) : null}
    </Section>
  );
}

function See({ signature, network }: { signature: string; network: string }) {
  return (
    <a className="small" href={transactionUrl(signature, network)} target="_blank" rel="noreferrer">
      See the transfer<span className="vh"> (opens in a new tab)</span>
    </a>
  );
}

const STATES: { word: string; state?: EarningState }[] = [
  { word: "All" },
  { word: "Waiting", state: "waiting" },
  { word: "Ready", state: "payable" },
  { word: "In your balance", state: "credited" },
  { word: "On its way", state: "in_payout" },
  { word: "In your wallet", state: "paid" },
  { word: "Held back", state: "held" },
];

function Orders({ which, onWhich, network }: { which: Which; onWhich: (which: Which) => void; network?: string }) {
  const [page, setPage] = React.useState<EarningBuildsPage | null>(null);
  const [failed, setFailed] = React.useState(false);
  const [older, setOlder] = React.useState(false);
  /** How many the page shows at least, also when it asks again. */
  const shown = React.useRef(1);
  const turn = React.useRef(0);

  const ask = React.useCallback(async () => {
    const mine = ++turn.current;
    try {
      const next = await loadBuilds(which, (found) => found >= shown.current);
      if (mine !== turn.current) return;
      shown.current = Math.max(next.builds.length, 1);
      setPage(next);
      setFailed(false);
    } catch {
      if (mine === turn.current) setFailed(true);
    }
    if (mine === turn.current) setOlder(false);
  }, [which]);
  useWhileSeen(ask);

  const rows = page?.builds ?? [];
  return (
    <Section title="Order by order">
      <div className="chips mt-4" role="group" aria-label="Which ones">
        {STATES.map(({ word, state }) => (
          <Button
            key={word}
            look="line"
            small
            aria-pressed={!which.payout && which.state === state}
            onClick={() => onWhich({ state })}
          >
            {word}
          </Button>
        ))}
        {which.payout ? (
          <Button look="line" small aria-pressed onClick={() => onWhich({})}>
            Of one transfer
          </Button>
        ) : null}
      </div>
      {rows.length > 0 ? (
        <div style={{ marginTop: 16 }}>
          <Rows label="Order by order">
            {rows.map((b) => (
              <Order key={b.build_id} b={b} network={network} />
            ))}
          </Rows>
        </div>
      ) : null}
      {rows.length === 0 || failed ? (
        <p role="status" className="soft" style={{ marginTop: 16 }}>
          {failed ? "This list does not answer right now. We ask again by ourselves." : page ? "Nothing here." : "One moment."}
        </p>
      ) : null}
      {page?.more ? (
        <div style={{ marginTop: 16 }}>
          <Button
            look="line"
            busy={older}
            onClick={() => {
              shown.current = rows.length + 1;
              setOlder(true);
              void ask();
            }}
          >
            Show older ones
          </Button>
        </div>
      ) : null}
    </Section>
  );
}

/** An older service does not say which of the two it was. */
const WHAT: Record<string, string> = { true: "A phone", false: "A build", undefined: "A build or phone" };

function Order({ b, network }: { b: EarningBuild; network?: string }) {
  const to = b.to ?? b.closed_at;
  const from = b.from ?? new Date(Date.parse(to) - b.minutes * 60_000).toISOString();
  const nothing = b.state === "refunded" || b.state === "own";
  return (
    <Row
      title={b.ai ? "AI models" : `${b.program ? "A program" : WHAT[String(b.phone)]}, ${many(b.minutes, "minute")}`}
      more={
        <>
          <span className="num">{whenOf(from)} to {dayOf(from) === dayOf(to) ? clock(to) : whenOf(to)}</span>
          {b.charged ? `. ${whatOf(b, b.charged)}.` : null}{" "}
          {b.running ? "Still running. " : null}
          {stateOf(b)}.{" "}
          <span className="num" title={b.build_id}>
            Number {b.build_id.slice(0, 8)}
          </span>
        </>
      }
    >
      <span className="amt num" style={{ textAlign: "end" }}>
        {grid(nothing ? "0" : b.amount)}
        {b.state === "paid" && b.signature && network ? (
          <>
            <br />
            <See signature={b.signature} network={network} />
          </>
        ) : null}
      </span>
    </Row>
  );
}

function whatOf(b: EarningBuild, charged: string): string {
  if (b.state === "own") return `You paid ${grid(charged)} yourself`;
  if (b.state === "refunded") return `${grid(charged)} went back to who paid it`;
  const percent = Math.round((Number(b.amount) / Number(charged)) * 100);
  const each = b.minutes > 1 ? ` at ${grid(String(Math.round(Number(charged) / b.minutes)))} each` : "";
  return `${percent} % of ${grid(charged)}${each}`;
}

/** "10 minutes", "24 hours", "hour". */
function spell(seconds: number): string {
  const [n, unit] = seconds % 3600 === 0 ? [seconds / 3600, "hour"] : [Math.ceil(seconds / 60), "minute"];
  return n === 1 ? unit : `${n} ${unit}s`;
}
