"use client";

import * as React from "react";

import { Button, Details, Facts, Trouble } from "@/design";
import { formatGrid, formatUnits } from "@/lib/grid";
import { read, useLook, type Look } from "@/lib/look";
import { ago, count, when } from "@/lib/words";

import { type About, Cases, type Standing, useSteady } from "../standing";
import { Book, End } from "./decide";

export type Receipt = {
  id: number;
  state: "checking" | "operator";
  text: string;
  may_book: boolean;
  may_close: boolean;
  may_send_back: boolean;
  /** More than one: what one buyer sent in one day, each below the price. */
  transfers: number;
  day?: string;
  receipt: boolean;
  /** What booking it adds. */
  credit: string;
  /** Nobody paid it. */
  test: boolean;
  token: string;
  decimals: number;
  amount: string;
  payer_check: string;
  payer?: string;
  transaction?: string;
  received_at: string;
  ping_id: string;
  payment_id: string;
  reference: string;
  workspace_id?: string;
  topup_id?: string;
  topup_known: boolean;
};

export type ReceiptPage = { receipts: Receipt[]; all: number; next: string };

const PATH = "/api/v1/admin/credit/receipts";

/** What came through Ping and is in no balance. A new look reads as many pages as somebody has opened. */
export function useReceipts(): { look: Look<ReceiptPage>; more: () => Promise<void> } {
  const most = React.useRef(0);
  const look = useLook(async () => {
    let page = await read<ReceiptPage>(PATH);
    while (page.next && page.receipts.length < most.current) {
      const after = await read<ReceiptPage>(`${PATH}?after=${encodeURIComponent(page.next)}`);
      page = { ...after, receipts: [...page.receipts, ...after.receipts] };
    }
    return page;
  });
  const more = () => {
    most.current = (look.data?.receipts.length ?? 0) + 1;
    return look.again();
  };
  return { look, more };
}

/** "10 USDC", "4.5 GRID in 3,000 transfers" */
export const amountOf = (r: Receipt) =>
  `${formatUnits(r.amount, r.decimals, r.token)}${r.transfers > 1 ? ` in ${count(r.transfers, "transfer")}` : ""}`;

const keyOf = (r: Receipt) => `ping-${r.id}`;

export const RECEIPTS: About<ReceiptPage, Receipt> = {
  rows: ({ receipts }) => receipts,
  key: keyOf,
  // One of a new buyer comes before the second ones of all others, and moves the last of a full page to the next one.
  gone: (r, { next }) => `${amountOf(r)} through Ping: it does not ${next ? "stand in this part of the list" : "wait"} any more.`,
};

/**
 * Money that came through Ping and is in no balance: what is wrong with each, everything that a person needs to
 * decide, and what can be done. Nothing to see while nothing waits.
 */
export function Receipts({ list, more, now }: { list: Standing<ReceiptPage, Receipt>; more: () => Promise<void>; now: number }) {
  const { look, places, say } = list;
  const { show } = useSteady();
  return (
    <>
      {look.error ? <Trouble>The payments through Ping could not be loaded, so some may wait: {look.error}</Trouble> : null}
      {places?.length ? (
        <Cases list={list} testId="receipt">
          {(r) => (
            <One
              receipt={r}
              now={now}
              onDone={(says) => {
                say(keyOf(r), says);
                void look.again();
              }}
              onNot={() => void look.again()}
            />
          )}
        </Cases>
      ) : null}
      {look.data?.next ? (
        <p className="row" style={{ marginTop: 12 }}>
          <span className="soft small">
            {look.data.receipts.length} of {count(look.data.all, "payment")}
          </span>
          <Button look="word" onClick={() => void more().then(show)}>
            Show more
          </Button>
        </p>
      ) : null}
    </>
  );
}

function One({ receipt: r, now, onDone, onNot }: { receipt: Receipt; now: number; onDone: (says: string) => void; onNot: () => void }) {
  const amount = amountOf(r);
  const name = `${amount}, entry ${r.id} from Ping`;
  const many = r.transfers > 1;
  const common = { path: `${PATH}/${r.id}`, name, onDone, onNot };
  return (
    <>
      <h3>{amount} came through Ping, and is in no balance</h3>
      <p className="soft small">
        {many ? "The newest arrived" : "Arrived"} {ago(r.received_at, now)}
        {r.state === "checking" ? ". The payer is being checked." : ""}
      </p>
      <p style={{ marginTop: 8 }}>{r.text}</p>
      {r.test ? <p style={{ marginTop: 8 }}>It is a test payment: nobody was charged.</p> : null}
      <div className="asks">
        {r.may_book ? (
          <Details title={`Put ${formatGrid(r.credit)} into a balance`}>
            <Book gets={formatGrid(r.credit)} balance={r.workspace_id} {...common} />
          </Details>
        ) : null}
        {r.may_close ? (
          <Details title="End it without GRID">
            <End
              mayGoBack={r.may_send_back}
              more={{ transfers: r.transfers } /* no more than was seen here */}
              backTo={`${amount} to ${r.payer || "the payer"}`}
              {...common}
            />
          </Details>
        ) : null}
        <Details title="All that we know of it">
          <Facts
            facts={[
              { name: "Entry", value: r.id },
              { name: many ? "The newest arrived" : "Arrived", value: when(r.received_at) },
              r.day ? { name: "Less than the price, on the day", value: r.day } : null,
              { name: "Pays for a payment", value: r.receipt ? "yes" : "no: Ping could not match it" },
              { name: "Check of the payer", value: r.payer_check },
              { name: "Payer", value: r.payer || "not named" },
              { name: "Transaction", value: r.transaction || "not one alone: look in our own wallet" },
              r.day ? null : { name: "Number at Ping", value: r.ping_id },
              { name: "Payment at Ping", value: r.payment_id },
              { name: "Reference", value: r.reference || "none" },
              { name: "Balance in the reference", value: r.workspace_id ?? "none that we can read" },
              {
                name: "Order in the reference",
                value: r.topup_id ? `${r.topup_id}, ${r.topup_known ? "known" : "not known here"}` : "none that we can read",
              },
            ]}
          />
        </Details>
      </div>
    </>
  );
}
