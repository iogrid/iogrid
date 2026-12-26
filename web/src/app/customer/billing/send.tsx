"use client";

import * as React from "react";
import { TriangleAlert } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { ApiError, browserApi } from "@/lib/api";
import { formatGrid, gridUnits } from "@/lib/grid";
import { transactionUrl } from "@/lib/solana/explorer";
import type { PayoutWallet, Send, Sending } from "@/lib/types";
import { cn } from "@/lib/utils";

const PATH = "/api/v1/customer/billing/sends";
/** How often the page looks while something is on its way: often at first, then less. */
const AGAIN = 3_000;
const SELDOM = 30_000;
/** After so long without a key we say what is wrong with an amount. */
const TYPED = 600;
/** For so long a transfer is expected to be under way, in milliseconds. */
const USUAL = 5 * 60_000;
/** One that began so lately is shown also when it has ended: he may have sent it from another tab, or before a reload. */
const LATELY = 15 * 60_000;
/** Where this tab keeps the presses without an answer. */
const KEPT = "iogrid.sends";

/**
 * The presses of which nobody knows yet what became, by workspace and amount. A page that is loaded again in this tab has them too,
 * but not for the next person who signs in here: his are his own.
 */
class Presses {
  private readonly ids: Map<string, string>;
  private readonly kept: string;
  constructor(person: string) {
    this.kept = `${KEPT}.${person}`;
    let kept: [string, string][] = [];
    try {
      kept = JSON.parse(sessionStorage.getItem(this.kept) ?? "[]") as [string, string][];
    } catch {
      // This browser keeps nothing: then only this page knows them.
    }
    this.ids = new Map(Array.isArray(kept) ? kept : []);
  }
  get size() {
    return this.ids.size;
  }
  /** The id for this press: the same one until the ledger has said what became of it. */
  id(press: string): string {
    const id = this.ids.get(press) ?? crypto.randomUUID();
    this.ids.set(press, id);
    this.keep();
    return id;
  }
  of(id: string | undefined): string | undefined {
    return [...this.ids].find(([, one]) => one === id)?.[0];
  }
  over(press: string) {
    this.ids.delete(press);
    this.keep();
  }
  private keep() {
    try {
      sessionStorage.setItem(this.kept, JSON.stringify([...this.ids]));
    } catch {
      // As above.
    }
  }
}

/**
 * Sends tokens from the balance to the wallet that is connected (ADR 0004, section 9). They leave
 * the balance at once and are on their way until the network is sure. Where nothing can be sent,
 * or the person is no owner or admin, there is nothing to see.
 */
export function SendToWallet({
  workspace,
  person = "",
  wallet,
  network,
  available,
  moved,
}: {
  workspace: string;
  person?: string;
  wallet: PayoutWallet;
  network: string;
  /** What is in the balance: when it changes, what can be sent has changed too. */
  available?: string;
  /** The balance is another one now. */
  moved: () => void;
}) {
  const [now, setNow] = React.useState<Sending | null>(null);
  const [silent, setSilent] = React.useState(false);
  const [open, setOpen] = React.useState(false);
  // What was on its way while he looked: he hears how it ended. The rest is in the list below.
  const [watched, setWatched] = React.useState("");
  const [asked, again] = React.useReducer((n: number) => n + 1, 0);
  const news = React.useRef<HTMLDivElement>(null);
  const opener = React.useRef<HTMLButtonElement>(null);
  // What he did last on this page: the element that he pressed is gone, and he goes on here.
  const did = React.useRef<"sent" | "closed" | "">("");
  // One more press, also after Cancel or a reload, is the same transfer until the ledger has said what became of it.
  const pressed = React.useRef<Presses | null>(null);
  const tell = React.useRef(moved);
  tell.current = moved;

  React.useEffect(() => {
    const presses = (pressed.current ??= new Presses(person));
    let gone = false;
    let wait = AGAIN;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const look = async () => {
      let more = true;
      if (!document.hidden) {
        try {
          const next = await browserApi().get<Sending>(`${PATH}?workspace_id=${workspace}`);
          if (gone) return;
          setSilent(false);
          setNow(next);
          more = next.last?.state === "on_its_way";
          const lost = presses.of(next.last?.id);
          if (more || lost) setWatched(next.last!.id);
          if (lost) {
            // It has arrived there, and only the answer was lost: he must not press once more.
            presses.over(lost);
            did.current = "sent";
            setOpen(false);
            tell.current();
          } else if (presses.size > 0 && wait < SELDOM) {
            more = true; // it may still arrive there
          }
        } catch (e) {
          if (gone) return;
          more = !(e instanceof ApiError && e.status < 500);
          setSilent(more);
        }
        wait = Math.min(wait * 1.2, SELDOM);
      }
      clearTimeout(timer);
      if (more && !gone) timer = setTimeout(look, wait);
    };
    void look();
    // He may have sent something from another tab in the meantime.
    const seen = () => void (document.hidden || look());
    document.addEventListener("visibilitychange", seen);
    return () => {
      gone = true;
      clearTimeout(timer);
      document.removeEventListener("visibilitychange", seen);
    };
  }, [workspace, person, wallet.id, available, asked]);

  const last = now?.last;
  const seen = last && (last.id === watched || Date.now() - Date.parse(last.at) < LATELY) ? last : undefined;
  const state = seen?.state;
  const before = React.useRef(state);
  React.useEffect(() => {
    if (before.current === "on_its_way" && state !== "on_its_way") tell.current();
    before.current = state;
  }, [state]);
  React.useEffect(() => {
    if (!open && did.current) (did.current === "sent" ? news : opener).current?.focus();
    did.current = "";
  }, [open]);

  if (now?.owner_only) {
    return (
      <p data-testid="send-owner-only" className="mt-4 border-t border-border pt-4 text-muted-foreground">
        Only the owner of this workspace can send its GRID to a wallet.
      </p>
    );
  }
  if (!now?.offered || !wallet.usable) return null;
  const underway = state === "on_its_way";
  return (
    <div data-testid="send" className="mt-4 border-t border-border pt-4">
      <div ref={news} tabIndex={-1} role="status" className={seen ? "mb-3 rounded-md border border-border-strong p-3" : "sr-only"}>
        {seen ? (
          <p>
            <strong className="font-medium">{formatGrid(seen.amount)}</strong> {became(seen)}
          </p>
        ) : null}
        {seen?.signature ? (
          <p className="mt-1">
            <Transfer signature={seen.signature} network={network} />
          </p>
        ) : null}
        {seen?.state === "arrived" ? (
          <p className="mt-1 text-muted-foreground">
            Your wallet app may not list this test token yet. The link shows the transfer: your GRID is there all the same.
          </p>
        ) : null}
      </div>
      {underway ? null : open && pressed.current ? (
        <Form
          workspace={workspace}
          wallet={wallet}
          now={now}
          pressed={pressed.current}
          onSent={(sent) => {
            did.current = "sent";
            setOpen(false);
            setWatched(sent.id);
            setNow({ ...now, last: sent });
            tell.current();
            again();
          }}
          onOther={() => {
            tell.current();
            again();
          }}
          onCancel={() => {
            did.current = "closed";
            setOpen(false);
          }}
        />
      ) : (
        <Button ref={opener} type="button" variant="outline" onClick={() => {
            setOpen(true);
            again();
          }}>
          Send GRID to my wallet
        </Button>
      )}
      <p role="status" className={silent ? "mt-2 text-muted-foreground" : "sr-only"}>
        {silent ? "There is no answer right now. Nothing is lost, and this page keeps trying." : ""}
      </p>
    </div>
  );
}

function became(s: Send): string {
  switch (s.state) {
    case "arrived":
      return `arrived in your wallet that ends in ${s.ends_in}.`;
    case "came_back":
      return `did not arrive and went back to your balance${s.reason ? `: ${s.reason}` : ""}.`;
    default:
      return `on the way to your wallet that ends in ${s.ends_in}. ${
        Date.now() - Date.parse(s.at) < USUAL
          ? "That takes a minute or two."
          : "It takes longer than usual. Nothing is lost: it arrives, or it goes back to your balance."
      }`;
  }
}

/** The transfer as everybody can see it. */
export function Transfer({ signature, network }: { signature: string; network: string }) {
  return (
    <a href={transactionUrl(signature, network)} target="_blank" rel="noreferrer" className="underline underline-offset-4">
      See the transfer<span className="sr-only"> (opens in a new tab)</span>
    </a>
  );
}

/** Why there is less to send than he has, or nothing at all. */
function because({ least, most, waits, today }: Sending): string {
  if (BigInt(waits) > 0n) return `Bought lately, to be sent a little later: ${formatGrid(waits)}.`;
  if (BigInt(today) < BigInt(least)) return "No more can be sent today. Tomorrow it goes on.";
  if (today === most) return "More than that cannot be sent today.";
  return "";
}

/** What is wrong with an amount, or nothing. */
function wrong(text: string, { least, most }: Sending): string {
  const amount = gridUnits(text);
  if (!text.trim()) return "Write how many GRID you want to send.";
  if (amount === null) return "Write a number, like 25 or 0.5, with a point and no comma.";
  if (amount < BigInt(least)) return `The least is ${formatGrid(least)}.`;
  if (amount > BigInt(most)) return `The most is ${formatGrid(most)} right now.`;
  return "";
}

function Form({
  workspace,
  wallet,
  now,
  pressed,
  onSent,
  onOther,
  onCancel,
}: {
  workspace: string;
  wallet: PayoutWallet;
  now: Sending;
  pressed: Presses;
  onSent: (sent: Send) => void;
  /** What he can send may be another amount now, or his press has arrived after all. */
  onOther: () => void;
  onCancel: () => void;
}) {
  const [text, setText] = React.useState("");
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState("");
  const [told, setTold] = React.useState(false);
  const field = React.useRef<HTMLInputElement>(null);
  const head = React.useRef<HTMLHeadingElement>(null);
  React.useEffect(() => {
    (field.current ?? head.current)?.focus();
  }, []);

  const endsIn = wallet.address.slice(-4);
  const nothing = BigInt(now.most) < BigInt(now.least);
  const why = because(now);
  const mistake = nothing ? "" : wrong(text, now);
  React.useEffect(() => {
    if (told || !text.trim()) return;
    const timer = setTimeout(() => setTold(true), TYPED);
    return () => clearTimeout(timer);
  }, [told, text]);
  const says = told ? mistake : "";
  const amount = mistake ? "" : String(gridUnits(text) ?? "");

  function write(value: string) {
    setText(value);
    setTold(false);
    setError("");
  }

  async function send(e: React.FormEvent) {
    e.preventDefault();
    if (busy) return;
    if (mistake || !amount) {
      setTold(true);
      field.current?.focus();
      return;
    }
    // Another amount is another transfer.
    const press = `${workspace} ${amount}`;
    const id = pressed.id(press);
    setBusy(true);
    setError("");
    try {
      const sent = await browserApi().post<Send>(PATH, { id, workspace_id: workspace, amount, wallet: wallet.id });
      pressed.over(press);
      onSent(sent);
    } catch (err) {
      setBusy(false);
      if (!(err instanceof ApiError) || err.status >= 500) {
        setError("There is no answer right now. Press the button once more: it is sent only once.");
      } else {
        // The ledger has looked for this id and refused it. Anybody else on the way knows nothing of it.
        if (REFUSED.has(err.code)) pressed.over(press);
        setError(REFUSED.get(err.code) ?? inPlainWords(err));
      }
      onOther();
    }
  }

  return (
    <form onSubmit={send} noValidate aria-labelledby="send-title" className="space-y-3">
      <h3 id="send-title" ref={head} tabIndex={-1} className="font-medium">
        Send GRID to your wallet that ends in {endsIn}
      </h3>
      {nothing ? (
        <p>{why || `There is nothing to send: the least is ${formatGrid(now.least)}, and what is held for what runs now stays here.`}</p>
      ) : (
        <>
          <div>
            <label htmlFor="send-amount" className="block">
              How many GRID? You can send up to {formatGrid(now.most)}.
            </label>
            <div className="mt-2 flex gap-2">
              <Input
                ref={field}
                id="send-amount"
                inputMode="decimal"
                autoComplete="off"
                value={text}
                onChange={(e) => write(e.target.value)}
                aria-invalid={says !== ""}
                aria-describedby="send-error send-why"
                className={cn("w-full text-base sm:w-40", says && "border-destructive ring-1 ring-destructive")}
              />
              <Button type="button" variant="outline" onClick={() => write(plain(now.most))}>
                All of it
              </Button>
            </div>
            <p id="send-error" role="alert" className={says ? "mt-2 flex items-center gap-2 font-medium" : "sr-only"}>
              {says ? (
                <>
                  <TriangleAlert aria-hidden="true" className="size-4 shrink-0 text-destructive" />
                  {says}
                </>
              ) : null}
            </p>
            <p id="send-why" className={why ? "mt-2 text-muted-foreground" : "sr-only"}>
              {why}
            </p>
          </div>
          <p className="text-muted-foreground">
            They leave your balance at once. When they have arrived, only you can send them on: we cannot take them back.
          </p>
        </>
      )}
      <p role="alert" className={error ? "font-medium" : "sr-only"}>
        {error}
      </p>
      <div className="flex flex-wrap gap-2">
        {nothing ? null : (
          <Button type="submit" aria-disabled={busy}>
            {busy ? "One moment…" : amount ? `Send ${formatGrid(amount)}` : "Send"}
          </Button>
        )}
        <Button type="button" variant="outline" disabled={busy} onClick={onCancel}>
          {nothing ? "Close" : "Cancel"}
        </Button>
      </div>
    </form>
  );
}

/** "1000500000000" → "1000.5", as he would write it. */
const plain = (units: string) => formatGrid(units).replace(/[^\d.]/g, "");

const STOPPED = "Nothing can be sent right now. Write to us, and we tell you why.";
/** What the ledger refuses after it has looked for the id: that press is over, and nothing went out for it. */
const REFUSED = new Map([
  ["send_open", "Something is on its way to your wallet already. Send the next one when it has arrived."],
  ["insufficient_credit", "There is less in your balance now. Nothing was sent."],
  ["too_little", "That is less than can be sent. Nothing was sent."],
  ["tokens_too_new", "Some of your tokens were bought lately and can be sent a little later. Nothing was sent."],
  ["daily_limit_reached", "So much cannot be sent today any more. Nothing was sent."],
  ["wallet_changed", "Your wallet has changed. Nothing was sent. Load this page again."],
  ["wallet_waits", "Your wallet is new, and nothing is sent to it yet. Nothing was sent."],
  ["account_frozen", STOPPED],
  ["payouts_stopped", STOPPED],
  ["other_content", "Your last try has arrived after all. You find it on this page."],
]);

/** Why there is no answer of the ledger. An earlier press may have arrived: so nothing is said about that. */
function inPlainWords(err: ApiError): string {
  return err.code === "owner_only"
    ? "Only the owner of this workspace can send its GRID to a wallet."
    : "That did not work. Please try again in a moment.";
}
