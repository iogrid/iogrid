"use client";

import * as React from "react";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { ApiError, browserApi } from "@/lib/api";
import { formatGrid, parseGrid } from "@/lib/grid";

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
type Waiting = { money: Entry[]; all: number };

const PATH = "/api/v1/admin/credit/money";

export const UUID = "\\s*[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}\\s*";
const LETTERS = "[1-9A-HJ-NP-Za-km-z]";

type Send = (call: () => Promise<unknown>, done: string) => Promise<boolean>;

/**
 * Money that came to our wallet: a person writes it down, and it stands here until a person
 * has made credit of it, or has ended it without.
 */
export function Money({ booked }: { booked: () => Promise<void> }) {
  const [{ money, all }, setWaiting] = React.useState<Waiting>({ money: [], all: 0 });
  const [error, setError] = React.useState<string | null>(null);

  const load = React.useCallback(async () => {
    try {
      setWaiting(await browserApi().get<Waiting>(PATH));
      setError(null);
    } catch (e) {
      setError((e as Error).message);
    }
  }, []);
  React.useEffect(() => void load(), [load]);

  /** Sends what a person decided. However often, and by whomever: the ledger does it once. */
  const send: Send = async (call, done) => {
    let worked = true;
    try {
      await call();
      toast.success(done);
    } catch (e) {
      worked = false;
      toast.error((e as Error).message);
    }
    await Promise.all([load(), booked()]);
    return worked;
  };

  return (
    <section aria-label="Money that came to our wallet" className="space-y-3">
      <h2 className="text-sm font-medium uppercase tracking-wide text-muted-foreground">
        Money that came to our wallet{all ? `: ${money.length} of ${all} wait` : ""}
      </h2>
      {error ? (
        <p
          role="alert"
          className="rounded-md border border-red-300 bg-red-50 p-3 text-sm text-red-800 dark:border-red-700 dark:bg-red-950 dark:text-red-200"
        >
          Could not load it, so some may wait: {error}
        </p>
      ) : null}
      {money.map((m) => (
        <One key={m.id} entry={m} send={send} />
      ))}
      <WriteDown send={send} />
    </section>
  );
}

function One({ entry: m, send }: { entry: Entry; send: Send }) {
  const [busy, setBusy] = React.useState(false);
  const name = `${formatGrid(m.amount)}, entry ${m.id}`;
  const once: Send = async (call, done) => {
    setBusy(true);
    const worked = await send(call, done);
    setBusy(false);
    return worked;
  };
  return (
    <Card data-testid="money">
      <CardHeader>
        <CardTitle>{name}</CardTitle>
      </CardHeader>
      <CardContent className="space-y-4 text-sm">
        <p>{m.note}</p>
        <dl className="grid grid-cols-1 gap-x-6 gap-y-1 text-xs sm:grid-cols-[max-content_1fr]">
          <Fact name="Transaction">{m.transaction}</Fact>
          <Fact name="Sender">{m.sender || "not known"}</Fact>
          <Fact name="Written down">
            {new Date(m.created_at).toLocaleString()} by {m.noted_by}
          </Fact>
          <Fact name="Confirmed by the chain">{m.checked ? "yes" : "no, only who wrote it down has looked"}</Fact>
        </dl>
        <Book entry={m} name={name} busy={busy} once={once} />
        <Close entry={m} name={name} busy={busy} once={once} />
      </CardContent>
    </Card>
  );
}

type Decision = { entry: Entry; name: string; busy: boolean; once: Send };

function Book({ entry: m, name, busy, once }: Decision) {
  const [workspace, setWorkspace] = React.useState("");
  const [reason, setReason] = React.useState("");
  return (
    <form
      aria-label={`Book ${name}`}
      className="flex flex-wrap items-end gap-3"
      onSubmit={(e) => {
        e.preventDefault();
        const body = { workspace_id: workspace.trim().toLowerCase(), reason };
        void once(() => browserApi().post(`${PATH}/${m.id}/book`, body), `${formatGrid(m.amount)} added to the workspace.`);
      }}
    >
      <Text label="Workspace that gets the credit" value={workspace} set={setWorkspace} pattern={UUID} />
      <Text label="Reason" value={reason} set={setReason} />
      <Button type="submit" disabled={busy}>
        Book it once
      </Button>
    </form>
  );
}

function Close({ entry: m, name, busy, once }: Decision) {
  const [reason, setReason] = React.useState("");
  const [back, setBack] = React.useState("");
  const group = React.useId();
  return (
    <form
      aria-label={`Close ${name}`}
      className="flex flex-wrap items-end gap-3"
      onSubmit={(e) => {
        e.preventDefault();
        const body = { sent_back: back === "yes", reason };
        void once(
          () => browserApi().post(`${PATH}/${m.id}/close`, body),
          body.sent_back ? "Closed. Now send the money back by hand, once." : "Closed without credit.",
        );
      }}
    >
      <fieldset className="space-y-1">
        <legend>End it without credit. Does the money go back to its sender?</legend>
        {[
          ["yes", "Yes. Press first: only after a yes here may it be sent, by hand"],
          ["no", "No"],
        ].map(([value, label]) => (
          <label key={value} className="flex items-center gap-2">
            <input type="radio" name={group} value={value} required checked={back === value} onChange={() => setBack(value!)} />
            {label}
          </label>
        ))}
      </fieldset>
      <Text label="Reason" value={reason} set={setReason} />
      <Button type="submit" variant="outline" disabled={busy}>
        Close it
      </Button>
    </form>
  );
}

function WriteDown({ send }: { send: Send }) {
  const [transaction, setTransaction] = React.useState("");
  const [sender, setSender] = React.useState("");
  const [amount, setAmount] = React.useState("");
  const [note, setNote] = React.useState("");
  const [busy, setBusy] = React.useState(false);
  // Why the chain has not confirmed it. Then a person has to say that he has looked himself.
  const [why, setWhy] = React.useState("");
  const [looked, setLooked] = React.useState(false);

  /** What he said about one transaction does not hold for another. */
  const change = (set: (v: string) => void) => (v: string) => {
    set(v);
    setWhy("");
    setLooked(false);
  };

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    const units = parseGrid(amount);
    if (!units) {
      toast.error("The amount is a number of GRID above 0, such as 100 or 0.5.");
      return;
    }
    const body = { transaction: transaction.trim(), sender: sender.trim() || undefined, amount: units, looked: looked || undefined, reason: note };
    const call = async () => {
      try {
        await browserApi().post(PATH, body);
      } catch (e) {
        if (e instanceof ApiError && e.code === "not_checked") setWhy(e.message);
        throw e;
      }
    };
    setBusy(true);
    if (await send(call, `${formatGrid(units)} written down, once for this transaction.`)) {
      for (const clear of [change(setTransaction), setSender, setAmount, setNote]) clear("");
    }
    setBusy(false);
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle>Write money down</CardTitle>
      </CardHeader>
      <CardContent>
        <form aria-label="Write money down" onSubmit={submit} className="flex flex-wrap items-end gap-3 text-sm">
          <p className="w-full text-xs text-muted-foreground">
            Look at the transaction on the chain first: it has succeeded, and it brought our own GRID to our wallet, by the address of
            its mint. The service asks the chain too, when it can. Then it waits here for a decision. A transaction is taken once, with all
            that it brought, and not when it came through Ping.
          </p>
          <Text label="Signature of the transaction" value={transaction} set={change(setTransaction)} pattern={`\\s*${LETTERS}{64,88}\\s*`} />
          <Text label="Amount in GRID" value={amount} set={change(setAmount)} />
          <Text label="Wallet that sent it, if you know it" value={sender} set={setSender} pattern={`\\s*${LETTERS}{32,44}\\s*`} optional />
          <Text label="What you know about it" value={note} set={setNote} />
          {why ? (
            <label className="flex w-full items-start gap-2">
              <input type="checkbox" className="mt-1" required checked={looked} onChange={(e) => setLooked(e.target.checked)} />
              <span>
                I have looked at it on the chain myself: it has succeeded, and it brought this amount of our own GRID to our wallet.
                <span className="block text-xs text-muted-foreground">The service has {why}.</span>
              </span>
            </label>
          ) : null}
          <Button type="submit" disabled={busy}>
            Write it down
          </Button>
        </form>
      </CardContent>
    </Card>
  );
}

type TextProps = { label: string; value: string; set: (v: string) => void; pattern?: string; optional?: boolean };

function Text({ label, value, set, pattern, optional }: TextProps) {
  return (
    <label className="min-w-48 flex-1 space-y-1">
      <span>{label}</span>
      <Input
        type="text"
        required={!optional}
        pattern={pattern}
        className={pattern && "font-mono"}
        value={value}
        onChange={(e) => set(e.target.value)}
      />
    </label>
  );
}

export function Fact({ name, children }: { name: string; children: React.ReactNode }) {
  return (
    <>
      <dt className="text-muted-foreground">{name}</dt>
      <dd className="break-all font-mono">{children}</dd>
    </>
  );
}
