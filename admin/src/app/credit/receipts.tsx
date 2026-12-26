"use client";

import * as React from "react";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { browserApi } from "@/lib/api";
import { formatGrid, formatUnits } from "@/lib/grid";

import { Fact, UUID } from "./money";

type Receipt = {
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

type Page = { receipts: Receipt[]; all: number; next: string };

const PATH = "/api/v1/admin/credit/receipts";

/**
 * Money that came through Ping and is no credit: what is wrong with each, everything that
 * a person needs to decide, and what he can do. Nothing to see while nothing waits.
 */
export function Receipts({ booked }: { booked: () => Promise<void> }) {
  const [page, setPage] = React.useState<Page>({ receipts: [], all: 0, next: "" });
  const [error, setError] = React.useState<string | null>(null);

  /** Reads the first page, or the one after what is shown. */
  const load = React.useCallback(async (after = "") => {
    try {
      const got = await browserApi().get<Page>(after ? `${PATH}?after=${encodeURIComponent(after)}` : PATH);
      setPage((old) => (after ? { ...got, receipts: [...old.receipts, ...got.receipts] } : got));
      setError(null);
    } catch (e) {
      setError((e as Error).message);
    }
  }, []);
  React.useEffect(() => void load(), [load]);

  /** Sends what the operator decided. However often, and by whomever: the ledger does it once. */
  async function decide(send: () => Promise<unknown>, done: string) {
    try {
      await send();
      toast.success(done);
    } catch (e) {
      toast.error((e as Error).message);
    }
    await Promise.all([load(), booked()]);
  }

  if (!page.receipts.length && !error) return null;
  return (
    <section aria-label="Payments that are no credit yet" className="space-y-3">
      <h2 className="text-sm font-medium uppercase tracking-wide text-muted-foreground">
        Payments that are no credit yet{page.all ? ` (${page.receipts.length} of ${page.all})` : ""}
      </h2>
      {error ? (
        <p
          role="alert"
          className="rounded-md border border-red-300 bg-red-50 p-3 text-sm text-red-800 dark:border-red-700 dark:bg-red-950 dark:text-red-200"
        >
          Could not load the payments through Ping, so some may wait: {error}
        </p>
      ) : null}
      {page.receipts.map((r) => (
        <One key={r.id} receipt={r} decide={decide} />
      ))}
      {page.next ? (
        <Button variant="outline" onClick={() => void load(page.next)}>
          Show more
        </Button>
      ) : null}
    </section>
  );
}

type Decide = (send: () => Promise<unknown>, done: string) => Promise<void>;

function One({ receipt: r, decide }: { receipt: Receipt; decide: Decide }) {
  const [workspace, setWorkspace] = React.useState(r.workspace_id ?? "");
  const [reason, setReason] = React.useState("");
  const [busy, setBusy] = React.useState(false);
  const amount = formatUnits(r.amount, r.decimals, r.token);
  const many = r.transfers > 1;
  const name = `${amount}${many ? ` in ${r.transfers.toLocaleString("en-US")} transfers` : ""}, entry ${r.id} from Ping`;
  const once: Decide = async (send, done) => {
    setBusy(true);
    await decide(send, done);
    setBusy(false);
  };

  return (
    <Card data-testid="receipt">
      <CardHeader>
        <CardTitle>
          {name}
          {r.state === "checking" ? ": the payer is being checked" : ""}
        </CardTitle>
      </CardHeader>
      <CardContent className="space-y-4 text-sm">
        <p>{r.text}</p>
        {r.test ? <p>It is a test payment: nobody was charged.</p> : null}
        <dl className="grid grid-cols-1 gap-x-6 gap-y-1 text-xs sm:grid-cols-[max-content_1fr]">
          <Fact name={many ? "The newest arrived" : "Arrived"}>{new Date(r.received_at).toLocaleString()}</Fact>
          {r.day ? <Fact name="Less than the price, on the day">{r.day}</Fact> : null}
          <Fact name="Pays for a payment">{r.receipt ? "yes" : "no: Ping could not match it"}</Fact>
          <Fact name="Check of the payer">{r.payer_check}</Fact>
          <Fact name="Payer">{r.payer || "not named"}</Fact>
          <Fact name="Transaction">{r.transaction || "not one alone: look in our own wallet"}</Fact>
          {r.day ? null : <Fact name="Number at Ping">{r.ping_id}</Fact>}
          <Fact name="Payment at Ping">{r.payment_id}</Fact>
          <Fact name="Reference">{r.reference || "none"}</Fact>
          <Fact name="Workspace in the reference">{r.workspace_id ?? "none that we can read"}</Fact>
          <Fact name="Top-up in the reference">
            {r.topup_id ? `${r.topup_id}, ${r.topup_known ? "known" : "not known here"}` : "none that we can read"}
          </Fact>
        </dl>

        {r.may_book ? (
          <form
            aria-label={`Book ${formatGrid(r.credit)} for ${name}`}
            className="flex flex-wrap items-end gap-3"
            onSubmit={(e) => {
              e.preventDefault();
              const body = { workspace_id: workspace.trim().toLowerCase(), reason };
              void once(
                () => browserApi().post(`${PATH}/${r.id}/book`, body),
                `${formatGrid(r.credit)} added to the workspace.`,
              );
            }}
          >
            <label className="min-w-72 flex-1 space-y-1">
              <span>Workspace that gets the credit</span>
              <Input required pattern={UUID} className="font-mono" value={workspace} onChange={(e) => setWorkspace(e.target.value)} />
            </label>
            <label className="min-w-48 flex-1 space-y-1">
              <span>Reason</span>
              <Input required value={reason} onChange={(e) => setReason(e.target.value)} />
            </label>
            <Button type="submit" disabled={busy}>
              Book {formatGrid(r.credit)} once
            </Button>
          </form>
        ) : null}
        {r.may_close ? <Close receipt={r} name={name} busy={busy} once={once} /> : null}
      </CardContent>
    </Card>
  );
}

function Close({ receipt: r, name, busy, once }: { receipt: Receipt; name: string; busy: boolean; once: Decide }) {
  const [reason, setReason] = React.useState("");
  const [chosen, setBack] = React.useState("");
  const back = r.may_send_back ? chosen : "no";
  const group = React.useId();
  return (
    <form
      aria-label={`Close ${name}`}
      className="flex flex-wrap items-end gap-3"
      onSubmit={(e) => {
        e.preventDefault();
        const body = { sent_back: back === "yes", transfers: r.transfers, reason }; // no more than was seen here
        void once(
          () => browserApi().post(`${PATH}/${r.id}/close`, body),
          back === "yes" ? "Closed. Now send the money back by hand, once." : "Closed without credit.",
        );
      }}
    >
      {r.may_send_back ? (
        <fieldset className="space-y-1">
          <legend>End it without credit. Does the money go back to the payer?</legend>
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
      ) : (
        <p>End it without credit. Nothing goes back to the payer from here.</p>
      )}
      <label className="min-w-48 flex-1 space-y-1">
        <span>Reason</span>
        <Input required value={reason} onChange={(e) => setReason(e.target.value)} />
      </label>
      <Button type="submit" variant="outline" disabled={busy}>
        Close it
      </Button>
    </form>
  );
}
