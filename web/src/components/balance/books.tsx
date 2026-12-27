"use client";

import * as React from "react";

import { Button, ButtonLink, Details, Ledger, Section, short } from "@/design";
import { transactionUrl } from "@/lib/solana/explorer";
import type { OwnerPayout } from "@/lib/types";
import { useWorkspaceLink } from "@/lib/use-workspace";
import { total, type Wallet } from "@/lib/wallet";
import { save } from "./file";
import { FULL, history, minutesOf, months, running } from "./lines";
import { About } from "./orders";
import { isOpen, nameOf, type TopUp } from "./shop";
import { dayOf, whenOf } from "./words";

/** So many lines are there at first. */
const FIRST = 20;

/** Everything that has changed the balance, by months, newest first. */
export function Books({
  read,
  topups,
  shown,
  mac,
  network,
}: {
  read: Wallet;
  topups: TopUp[];
  /** The order that stands above already. */
  shown: readonly (string | undefined)[];
  mac?: string;
  /** Where what was sent can be seen. */
  network?: string;
}) {
  const link = useWorkspaceLink();
  const [older, setOlder] = React.useState(false);
  const { balance, earnings, own } = read;
  if (read.loading) return null;
  const books = balance?.books;
  const past = history({
    lines: books?.lines ?? [],
    has: books ? BigInt(books.available) + BigInt(books.reserved) : 0n,
    topups,
    names: { mac, receipt: (topup) => link(`/balance/receipt/${topup}`) },
    network,
  });
  const now = balance && books ? running(balance.now, total(balance), BigInt(books.available) + BigInt(books.reserved)) : [];
  const all = months([...now, ...past], books?.lines ?? []);
  const many = now.length + past.length;
  // Half a month has no sums and no file. The newest of them is named, for the others are before it.
  const cut = all.filter((month) => !month.sums);
  let room = older ? many : FIRST;
  const unpaid = topups.filter((t) => !shown.includes(t.id) && !isOpen(t) && t.added === "0" && t.taken_back === "0");
  const payouts = own ? (earnings?.payouts ?? []) : [];
  return (
    <div className="sec" style={{ paddingTop: "1.25rem" }} data-testid="history">
      {!balance ? null : many === 0 ? (
        <Section title="What came and went">
          <p className="soft" style={{ margin: "0.625rem 0 1.25rem" }}>
            Nothing yet. The first line comes when you buy GRID, or when a Mac of yours earns.
          </p>
        </Section>
      ) : (
        all.map((month) => {
          const lines = month.lines.slice(0, Math.max(room, 0));
          room -= lines.length;
          return lines.length ? (
            <Section
              key={month.name}
              title={month.name}
              more={
                // Of a month of which every line is there: half a month is nothing for the books.
                month.sums && month.lines.some((l) => l.kind !== "run") ? (
                  <Button look="word" onClick={() => save(month)} about={month.name}>
                    Save as a file
                  </Button>
                ) : undefined
              }
            >
              <Ledger lines={lines} sums={month.sums} />
              {month.minutes ? (
                <p className="soft small" style={{ marginTop: 8 }} data-testid="minutes">
                  {minutesOf(month)}
                </p>
              ) : null}
            </Section>
          ) : null;
        })
      )}
      {!older && many > FIRST ? (
        <Button look="word" onClick={() => setOlder(true)}>
          Show older ones
        </Button>
      ) : null}
      {(older || many <= FIRST) && cut.length ? (
        <p className="small" data-testid="cut">
          Only the newest {FULL} of each kind are shown, so {cut[0].name} {cut.length > 1 ? "and the months before have" : "has"} no
          file here. The number above has all of it.
        </p>
      ) : null}
      {unpaid.length ? (
        <Details title="Orders without a payment">
          <ul className="list" data-testid="unpaid">
            {unpaid.map((t) => (
              <li key={t.id} data-testid="unpaid-order" data-state={t.state}>
                <b>
                  {short(BigInt(t.amount))} GRID, {nameOf(t).toLowerCase()}
                </b>
                <p className="small">{whenOf(t.created_at)}</p>
                <p className="soft">
                  <About top={t} />
                </p>
              </li>
            ))}
          </ul>
        </Details>
      ) : null}
      {payouts.length ? (
        <Details title="What went straight to your wallet">
          <p className="soft">This was never in your balance, so it is not in the lines above.</p>
          <dl className="kv" data-testid="payouts">
            {payouts.map((p) => (
              <Went key={p.id} payout={p} network={earnings!.network} />
            ))}
          </dl>
        </Details>
      ) : null}
      <nav aria-label="More about your balance" className="row" style={{ marginTop: 28 }}>
        <ButtonLink look="word" href="/balance/earned">
          What my computers earned
        </ButtonLink>
        <ButtonLink look="word" href="/balance/earned#wallet">
          My wallet
        </ButtonLink>
      </nav>
    </div>
  );
}

function Went({ payout: p, network }: { payout: OwnerPayout; network: string }) {
  return (
    <div>
      <dt>
        {dayOf(p.paid_at ?? p.returned_at ?? p.created_at)}
        <br />
        <span className="small">
          {p.returned_at
            ? `It came back${p.return_reason ? `: ${p.return_reason}` : ""}. It is sent once more.`
            : p.paid_at
              ? `In the wallet that ends in ${p.wallet.slice(-4)}`
              : `On its way to the wallet that ends in ${p.wallet.slice(-4)}`}
        </span>
      </dt>
      <dd>
        <span className="num">{short(BigInt(p.amount))} GRID</span>
        {p.signature ? (
          <>
            <br />
            <a className="small" href={transactionUrl(p.signature, network)} target="_blank" rel="noreferrer">
              See the transfer<span className="vh"> (opens in a new tab)</span>
            </a>
          </>
        ) : null}
      </dd>
    </div>
  );
}
