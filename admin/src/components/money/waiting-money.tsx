"use client";

import * as React from "react";
import { toast } from "sonner";

import { Button, Details, Facts, Input, Sentence, Trouble } from "@/design";
import { ApiError, browserApi } from "@/lib/api";
import { formatGrid, parseGrid } from "@/lib/grid";
import { read, useLook } from "@/lib/look";
import { ago, when } from "@/lib/words";

import { useSend } from "../cases";
import { type About, Cases, type Standing } from "../standing";
import { Book, End } from "./decide";

type Entry = {
  id: number;
  transaction: string;
  sender?: string;
  amount: string;
  note: string;
  noted_by: string;
  checked: boolean;
  created_at: string;
};
export type Waiting = { money: Entry[]; all: number };

const PATH = "/api/v1/admin/credit/money";
const LETTERS = "[1-9A-HJ-NP-Za-km-z]";

/** Money that came to our own wallet, written down by a person, and in no balance yet. */
export const useWaitingMoney = () => useLook(() => read<Waiting>(PATH));

const keyOf = (m: Entry) => `money-${m.id}`;

export const MONEY: About<Waiting, Entry> = {
  rows: ({ money }) => money,
  key: keyOf,
  gone: (m, { money, all }) => `${formatGrid(m.amount)} in our wallet: they do not ${all > money.length ? "stand in this part of the list" : "wait"} any more.`,
};

/** Each waits here until a person has put it into a balance, or has ended it without. */
export function WaitingMoney({ list, now }: { list: Standing<Waiting, Entry>; now: number }) {
  const { look, places, say } = list;
  return (
    <>
      {look.error ? <Trouble>The money in our wallet could not be loaded, so some may wait: {look.error}</Trouble> : null}
      {look.data && look.data.all > look.data.money.length ? (
        <p className="soft small">
          {look.data.money.length} of {look.data.all} that wait stand here.
        </p>
      ) : null}
      {places?.length ? (
        <Cases list={list} testId="money">
          {(m) => (
            <One
              entry={m}
              now={now}
              onDone={(says) => {
                say(keyOf(m), says);
                void look.again();
              }}
              onNot={() => void look.again()}
            />
          )}
        </Cases>
      ) : null}
    </>
  );
}

function One({ entry: m, now, onDone, onNot }: { entry: Entry; now: number; onDone: (says: string) => void; onNot: () => void }) {
  const amount = formatGrid(m.amount);
  const common = { path: `${PATH}/${m.id}`, name: `${amount}, entry ${m.id}`, onDone, onNot };
  return (
    <>
      <h3>{amount} came to our wallet, and are in no balance</h3>
      <p className="soft small">
        Written down {ago(m.created_at, now)} by {m.noted_by}
      </p>
      <p style={{ marginTop: 8 }}>{m.note}</p>
      <div className="asks">
        <Details title={`Put ${amount} into a balance`}>
          <Book gets={amount} {...common} />
        </Details>
        <Details title="End it without GRID">
          <End backTo={`${amount} to ${m.sender || "who sent them"}`} {...common} />
        </Details>
        <Details title="All that we know of it">
          <Facts
            facts={[
              { name: "Entry", value: m.id },
              { name: "Transaction", value: m.transaction },
              { name: "Sender", value: m.sender || "not known" },
              { name: "Written down", value: `${when(m.created_at)} by ${m.noted_by}` },
              { name: "Confirmed by the chain", value: m.checked ? "yes" : "no, only who wrote it down has looked" },
            ]}
          />
        </Details>
      </div>
    </>
  );
}

/** Writes money down that came to our wallet. After that it waits for a decision. */
export function WriteDown({ onDone }: { onDone?: () => void }) {
  const [transaction, setTransaction] = React.useState("");
  const [sender, setSender] = React.useState("");
  const [amount, setAmount] = React.useState("");
  const [note, setNote] = React.useState("");
  const [mistake, setMistake] = React.useState(0);
  // Why the chain has not confirmed it. Then a person has to say: I have looked myself.
  const [why, setWhy] = React.useState("");
  const [looked, setLooked] = React.useState(false);
  const { busy, send } = useSend();

  /** What was said about one transaction does not hold for another. */
  const change = (set: (v: string) => void) => (v: string) => {
    set(v);
    setWhy("");
    setLooked(false);
    setMistake(0);
  };

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    const units = parseGrid(amount);
    if (!units) {
      setMistake((n) => n + 1);
      return;
    }
    const body = { transaction: transaction.trim(), sender: sender.trim() || undefined, amount: units, looked: looked || undefined, reason: note };
    const worked = await send(async () => {
      try {
        await browserApi().post(PATH, body);
      } catch (e) {
        if (e instanceof ApiError && e.code === "not_checked") setWhy(e.message);
        throw e;
      }
    });
    if (!worked) return;
    toast.success(`${formatGrid(units)} written down, once for this transaction. It waits on Today for a decision.`);
    for (const clear of [change(setTransaction), setSender, setAmount, setNote]) clear("");
    onDone?.();
  }

  return (
    <form aria-label="Write money down" onSubmit={submit} className="form">
      <p className="soft">
        Look at the transaction on the chain first: it has succeeded, and it brought our own GRID to our wallet, by the address of its
        mint. The service asks the chain too, when it can. A transaction is taken once, with all that it brought, and not when it came
        through Ping.
      </p>
      <Input
        label="Signature of the transaction"
        required
        autoComplete="off"
        pattern={`\\s*${LETTERS}{64,88}\\s*`}
        value={transaction}
        onChange={(e) => change(setTransaction)(e.target.value)}
      />
      <Input
        label="How many GRID"
        required
        inputMode="decimal"
        value={amount}
        onChange={(e) => change(setAmount)(e.target.value)}
        mistake={mistake ? NO_AMOUNT : undefined}
        asked={mistake}
      />
      <Input
        label="Wallet that sent it, if you know it"
        autoComplete="off"
        pattern={`\\s*${LETTERS}{32,44}\\s*`}
        value={sender}
        onChange={(e) => setSender(e.target.value)}
      />
      <Sentence label="What you know about it" required value={note} onChange={(e) => setNote(e.target.value)} />
      {why ? (
        <label className="tick">
          <input type="checkbox" required checked={looked} onChange={(e) => setLooked(e.target.checked)} />
          <span>
            I have looked at it on the chain myself: it has succeeded, and it brought this amount of our own GRID to our wallet.
            <small>The service has {why}.</small>
          </span>
        </label>
      ) : null}
      <Button type="submit" busy={busy}>
        Write it down
      </Button>
    </form>
  );
}

export const NO_AMOUNT = "The amount is a number of GRID above 0, such as 100 or 0.5.";
