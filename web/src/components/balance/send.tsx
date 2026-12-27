"use client";

import * as React from "react";
import Link from "next/link";
import type { Route } from "next";

import { WorkspaceNotice } from "@/components/dashboard/workspace-notice";
import { isConnecting, PingWallet, WALLET } from "@/components/wallet/ping-wallet";
import { atMost, Button, ButtonLink, Decide, Details, Fit, Foot, Input } from "@/design";
import { ApiError, browserApi } from "@/lib/api";
import { formatWhen } from "@/lib/format";
import { formatGrid, gridUnits } from "@/lib/grid";
import { goes } from "@/lib/home/keep";
import { transactionUrl } from "@/lib/solana/explorer";
import type { OwnerEarnings, OwnerWallet, PayoutWallet, Send, Sending } from "@/lib/types";
import { useLate } from "@/lib/use-late";
import { useSettled } from "@/lib/use-settled";
import { useFresh } from "@/lib/use-while-seen";
import { useWorkspace, useWorkspaceLink } from "@/lib/use-workspace";
import { sumOf, useWallet } from "@/lib/wallet";

const PATH = "/api/v1/customer/billing/sends";
/** How often the page looks while something is on its way: often at first, then less. */
const AGAIN = 3_000;
const SELDOM = 30_000;
/** After so long without a key we say what is wrong with an amount. */
const TYPED = 600;
/** For so long a transfer is expected to be under way, in milliseconds. */
const USUAL = 5 * 60_000;
/** What ended so lately is still said above the form. */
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

/** The page: from the balance to the wallet that is his own. */
export function SendPage({ person = "" }: { /** The id of whoever is signed in. */ person?: string }) {
  const { id, error, all } = useWorkspace();
  const team = all.find((w) => w.id === id && !w.own)?.name;
  const [title, setTitle] = React.useState("");
  const link = useWorkspaceLink();
  return (
    <main id="page" tabIndex={-1} className="io has-bar has-decide outline-none">
      <section className="head">
        <div className="in1">
          <Link className="back" href={link("/balance") as Route}>
            Balance
          </Link>
          <Title>{title || (team ? `Send from ${team}` : "Send to my wallet")}</Title>
          {id ? <Mine key={id} workspace={id} person={person} setTitle={setTitle} /> : error ? <WorkspaceNotice error={error} /> : <p className="soft">One moment.</p>}
        </div>
      </section>
      <Foot />
    </main>
  );
}

/** With another step comes another heading, and whoever hears the page goes on there. */
function Title({ children }: { children: string }) {
  const ref = React.useRef<HTMLHeadingElement>(null);
  const before = React.useRef(children);
  React.useEffect(() => {
    if (before.current !== children) ref.current?.focus();
    before.current = children;
  }, [children]);
  return (
    <h1 ref={ref} tabIndex={-1} className="outline-none">
      {children}
    </h1>
  );
}

function Mine({ workspace, person, setTitle }: { workspace: string; person: string; setTitle: (title: string) => void }) {
  const { value: mine, set } = useFresh<OwnerWallet>(WALLET);
  const late = useLate(!mine);
  const read = useWallet();
  const wallet = mine?.wallet;
  const without = !!mine && !wallet;
  // As it was when the page came: it does not close under him when he has said yes.
  const [connecting] = React.useState(isConnecting);
  // With his wallet the part that connects it goes to another place, so what became of it is said here.
  const [news, setNews] = React.useState("");
  const changed = (now: OwnerWallet, words = "") => {
    if (now.wallet && !wallet) setNews(`Your wallet that ends in ${now.wallet.address.slice(-4)} is connected.`);
    if (!now.wallet && wallet) setNews(words);
    set(now);
  };
  const step = React.useCallback(
    (title: string) => {
      if (title) setNews("");
      setTitle(title);
    },
    [setTitle],
  );
  React.useEffect(() => {
    if (without) setTitle("First you need a wallet.");
    return () => setTitle("");
  }, [without, setTitle]);
  if (!mine) {
    return (
      <p role="status" className="soft">
        {late ? "We cannot reach ioGrid. We try again by ourselves." : "One moment."}
      </p>
    );
  }
  const said = (
    <p role="status" className={news ? "key" : "vh"}>
      {news}
    </p>
  );
  if (!wallet) {
    return (
      <div data-testid="wallet">
        {said}
        <div className="two" style={{ marginTop: "1rem" }}>
          <div>
            <p className="lead">A wallet is a purse for GRID outside of ioGrid. Only you can open it, not even we.</p>
            {mine.connects_ping ? (
              <div style={{ marginTop: 20 }}>
                <PingWallet first heading="h2" mine={mine} onChange={changed} here="/balance/send" />
              </div>
            ) : (
              <p className="soft" style={{ marginTop: 14 }}>
                No wallet can be connected right now. Your GRID stay here, and nothing of them is lost.
              </p>
            )}
          </div>
          <ul className="list hide-m" style={{ marginTop: 0 }}>
            <li>
              <b>You need not send</b>
              <p className="small">Here your GRID pay for phones, for as long as you like.</p>
            </li>
            <li>
              <b>Nothing can be taken from it</b>
              <p className="small">We only ever send to your wallet.</p>
            </li>
          </ul>
        </div>
      </div>
    );
  }
  return (
    <div data-testid="wallet">
      {said}
      <SendToWallet
        workspace={workspace}
        person={person}
        wallet={wallet}
        network={mine.network}
        all={sumOf(read).all}
        available={read.balance?.books.available}
        moved={read.again}
        setTitle={step}
      />
      <div className="besides">
        {read.own && read.earnings ? <Always earnings={read.earnings} wallet={wallet} again={read.again} /> : null}
        <Details title={mine.connects_ping ? "Another wallet, or none" : "Disconnect this wallet"} open={connecting}>
          <PingWallet heading="h2" mine={mine} onChange={changed} here="/balance/send" />
        </Details>
      </div>
    </div>
  );
}

const nameOf = (wallet: PayoutWallet) => (wallet.ping ? "My Ping wallet" : "My wallet");

/**
 * Sends from the balance to the wallet that is connected (ADR 0004, section 9), in three steps: how many, is this
 * right, and sent. They leave the balance at once and are on their way until the network is sure. An admin
 * sees that it is up to the owner.
 */
export function SendToWallet({
  workspace,
  person = "",
  wallet,
  network,
  all,
  available,
  moved,
  setTitle,
}: {
  workspace: string;
  person?: string;
  wallet: PayoutWallet;
  network: string;
  /** What he has, in the smallest unit; null while nobody can say it. */
  all: bigint | null;
  /** What is in the balance: when it changes, what can be sent has changed too. */
  available?: string;
  /** The balance is another one now. */
  moved: () => void;
  setTitle: (title: string) => void;
}) {
  const [now, setNow] = React.useState<Sending | null>(null);
  const [silent, setSilent] = React.useState(false);
  // The answer was a no, and stays one: why.
  const [barred, setBarred] = React.useState("");
  // What was on its way while he looked: he hears how it ended. The rest is in the history.
  const [watched, setWatched] = React.useState("");
  // He has read how the last one ended, and goes on.
  const [read, setRead] = React.useState("");
  const [asked, again] = React.useReducer((n: number) => n + 1, 0);
  // What he has written, and whether he looks at it once more.
  const [text, setText] = React.useState("");
  const [looks, setLooks] = React.useState(false);
  // What stays after the one he has just sent: the balance needs a moment to say it.
  const [stays, setStays] = React.useState<{ id: string; nano: bigint } | null>(null);
  // One more press, also after a reload, is the same transfer until the ledger has said what became of it.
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
          setBarred("");
          setNow(next);
          more = next.last?.state === "on_its_way";
          const lost = presses.of(next.last?.id);
          if (more || lost) setWatched(next.last!.id);
          if (lost) {
            // It has arrived there, and only the answer was lost: he must not press once more.
            presses.over(lost);
            setLooks(false);
            setText("");
            tell.current();
          } else if (presses.size > 0 && wait < SELDOM) {
            more = true; // it may still arrive there
          }
        } catch (e) {
          if (gone) return;
          const no = e instanceof ApiError && e.status < 500 ? e : undefined;
          more = !no;
          setSilent(more);
          setBarred(no ? no.code || "no" : "");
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
  const seen = last && last.id !== read && (last.id === watched || Date.now() - Date.parse(last.at) < LATELY) ? last : undefined;
  const state = seen?.state;
  const before = React.useRef(state);
  React.useEffect(() => {
    if (before.current === "on_its_way" && state !== "on_its_way") tell.current();
    before.current = state;
  }, [state]);

  // Something is on its way, or it has ended while he looked: that is all there is to say then.
  const ended = !!seen && (state === "on_its_way" || seen.id === watched);
  const title = ended ? { on_its_way: "Sent.", arrived: "It has arrived.", came_back: "It came back." }[seen.state] : looks ? "Is this right?" : "";
  React.useEffect(() => {
    setTitle(title);
    return () => setTitle("");
  }, [title, setTitle]);

  if (now?.owner_only || (!now && barred === "owner_only")) {
    return (
      <p data-testid="send-owner-only" className="lead" style={{ marginTop: 14 }}>
        Only the owner can send GRID from here to a wallet.
      </p>
    );
  }
  if (!wallet.usable) {
    return (
      <p data-testid="send-waits" className="lead" style={{ marginTop: 14 }}>
        Your wallet that ends in <b>{wallet.address.slice(-4)}</b> is new. For your safety nothing is sent to it before{" "}
        {formatWhen(wallet.usable_at)}. Until then your GRID stay here.
      </p>
    );
  }
  if (!now && barred) return <Nothing />;
  if (!now || !pressed.current) {
    return (
      <p role="status" className="soft" style={{ marginTop: 14 }}>
        {silent ? "There is no answer right now. Nothing is lost, and this page keeps trying." : "One moment."}
      </p>
    );
  }
  if (!now.offered && !seen) return <Nothing />;
  const amount = ended ? 0n : (gridUnits(text) ?? 0n);
  const stay =
    all === null ? null : ended && stays?.id === seen.id && seen.state !== "came_back" ? stays.nano : all > amount ? all - amount : 0n;
  return (
    <div className="two" style={{ marginTop: "1.75rem" }}>
      {stay === null ? (
        <div className="hide-m" />
      ) : (
        <div className="stay" data-step={looks && !ended ? "1" : undefined}>
          <Fit nano={stay} data-testid="stays" />
          <p>GRID stay here</p>
        </div>
      )}
      <div data-testid="send">
        <div role="status" className={seen ? undefined : "vh"} style={seen && !ended ? { marginBottom: 20 } : undefined}>
          {seen ? (
            <p className={ended ? "lead" : "key"}>
              <b>{formatGrid(seen.amount)}</b> {became(seen, nameOf(wallet))}
            </p>
          ) : null}
          {seen?.signature ? (
            <p style={{ marginTop: 6 }}>
              <Transfer signature={seen.signature} network={network} />
            </p>
          ) : null}
          {seen?.state === "arrived" && network !== "mainnet-beta" ? (
            <p className="soft" style={{ marginTop: 6 }}>
              Your wallet app may not list test GRID yet. The link shows the transfer: they are there all the same.
            </p>
          ) : null}
        </div>
        {ended ? (
          <div className="row" style={{ marginTop: 20 }}>
            <Good />
            {state !== "on_its_way" && now.offered ? (
              <Button look="word" onClick={() => setRead(seen.id)}>
                Send more
              </Button>
            ) : null}
          </div>
        ) : (
          <Form
            workspace={workspace}
            wallet={wallet}
            now={now}
            all={all}
            pressed={pressed.current}
            text={text}
            onText={setText}
            looks={looks}
            onLooks={setLooks}
            onSent={(sent) => {
              if (all !== null) setStays({ id: sent.id, nano: all > amount ? all - amount : 0n });
              setLooks(false);
              setText("");
              setWatched(sent.id);
              setNow({ ...now, last: sent });
              tell.current();
              again();
            }}
            onOther={() => {
              tell.current();
              again();
            }}
          />
        )}
        <p role="status" className={silent ? "soft" : "vh"} style={silent ? { marginTop: 10 } : undefined}>
          {silent ? "There is no answer right now. Nothing is lost, and this page keeps trying." : ""}
        </p>
      </div>
    </div>
  );
}

function Good() {
  const link = useWorkspaceLink();
  return <ButtonLink href={link("/balance")}>Good</ButtonLink>;
}

function became(s: Send, wallet: string): string {
  switch (s.state) {
    case "arrived":
      return `arrived in your wallet that ends in ${s.ends_in}.`;
    case "came_back":
      return `did not arrive and went back to your balance${s.reason ? `: ${s.reason}` : ""}.`;
    default:
      return `are on their way to ${wallet}, which ends in ${s.ends_in}. ${
        Date.now() - Date.parse(s.at) < USUAL
          ? "That takes a minute or two."
          : "It takes longer than usual. Nothing is lost: they arrive, or they go back to your balance."
      }`;
  }
}

/** The transfer as everybody can see it. */
export function Transfer({ signature, network }: { signature: string; network: string }) {
  return (
    <a href={transactionUrl(signature, network)} target="_blank" rel="noreferrer">
      See the transfer<span className="vh"> (opens in a new tab)</span>
    </a>
  );
}

/** Why there is less to send than he has, or nothing at all. */
function because({ least, waits, today }: Sending): string {
  if (BigInt(waits) > 0n) return `Bought lately, to be sent a little later: ${formatGrid(waits)}.`;
  if (BigInt(today) < BigInt(least)) return "No more can be sent today. Tomorrow it goes on.";
  return "";
}

/** The most that he can send is what is left of today, and not what he has. */
const onlyToday = ({ most, today }: Sending) => today === most;

/** What is wrong with an amount, or nothing. */
function wrong(text: string, now: Sending): string {
  const { least, most } = now;
  const amount = gridUnits(text);
  if (!text.trim()) return "Write how many GRID you want to send.";
  if (amount === null) return "Write a number, like 25 or 0.5, with a point and no comma.";
  if (amount < BigInt(least)) return `The least is ${formatGrid(least)}.`;
  if (amount > BigInt(most)) return `The most is ${formatGrid(most)} ${onlyToday(now) ? "today" : "right now"}.`;
  return "";
}

function Form({
  workspace,
  wallet,
  now,
  all,
  pressed,
  text,
  onText,
  looks,
  onLooks,
  onSent,
  onOther,
}: {
  workspace: string;
  wallet: PayoutWallet;
  now: Sending;
  /** What he has, or null while nobody can say it. */
  all: bigint | null;
  pressed: Presses;
  text: string;
  onText: (text: string) => void;
  /** He looks at it once more: the next press sends. */
  looks: boolean;
  onLooks: (looks: boolean) => void;
  onSent: (sent: Send) => void;
  /** What he can send may be another amount now, or his press has arrived after all. */
  onOther: () => void;
}) {
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState("");
  const [told, setTold] = React.useState(false);
  // How often he has gone on with a mistake: he hears and sees it each time.
  const [asked, ask] = React.useReducer((n: number) => n + 1, 0);
  const field = React.useRef<HTMLInputElement>(null);

  const endsIn = wallet.address.slice(-4);
  const nothing = BigInt(now.most) < BigInt(now.least);
  const why = because(now);
  const mistake = nothing ? "" : wrong(text, now);
  React.useEffect(() => {
    if (told || !text.trim()) return;
    const timer = setTimeout(() => setTold(true), TYPED);
    return () => clearTimeout(timer);
  }, [told, text]);
  React.useEffect(() => {
    if (looks && mistake) onLooks(false); // what he can send is less by now
  }, [looks, mistake, onLooks]);
  const ready = useSettled(looks);
  const says = told ? mistake : "";
  const amount = mistake ? "" : String(gridUnits(text) ?? "");

  function write(value: string) {
    onText(value);
    setTold(false);
    setError("");
  }

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    if (busy || !ready) return;
    if (mistake || !amount) {
      setTold(true);
      ask();
      field.current?.focus();
      field.current?.select();
      return;
    }
    if (!looks) {
      setError("");
      onLooks(true);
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
        onLooks(false);
      }
      onOther();
    }
  }

  if (nothing) {
    return <p className="lead">{why || `There is nothing to send: the least is ${formatGrid(now.least)}, and what is set aside for what is open now stays here.`}</p>;
  }
  return (
    <form onSubmit={submit} noValidate>
      {looks ? (
        <>
          <dl className="kv">
            <div>
              <dt>You send</dt>
              <dd>{formatGrid(amount)}</dd>
            </div>
            <div>
              <dt>It takes</dt>
              <dd>a minute or two</dd>
            </div>
          </dl>
          <p className="soft" style={{ marginTop: 18 }}>
            To
          </p>
          <p>
            <b>{nameOf(wallet)}</b>, ends in <b>{endsIn}</b>
          </p>
          <p style={{ margin: "1rem 0" }}>
            <b>Not even we can bring it back.</b> Look at the last four letters.
          </p>
        </>
      ) : (
        <>
          <Input
            ref={field}
            id="send-amount"
            label="How many GRID?"
            inputMode="decimal"
            autoComplete="off"
            value={text}
            onChange={(e) => write(e.target.value)}
            mistake={says}
            asked={asked}
          />
          <p className="row between" style={{ margin: "2px 0 16px" }}>
            {/* One sentence about the limit is enough: while the mistake says it, this one does not. */}
            <span className="soft small">
              {says ? "" : `You can send up to ${atMost(BigInt(now.most))} GRID${onlyToday(now) ? " today" : ""}.`}
            </span>
            <Button look="word" small onClick={() => write(plain(now.most))}>
              {BigInt(now.most) === all ? "All" : "The most,"} {atMost(BigInt(now.most))} GRID
            </Button>
          </p>
          {why ? (
            <p id="send-why" className="soft small" style={{ marginBottom: 16 }}>
              {why}
            </p>
          ) : null}
          <p style={{ marginBottom: 16 }}>
            To <b>{nameOf(wallet)}</b>, ends in <b>{endsIn}</b>
          </p>
        </>
      )}
      <Decide>
        <p role="alert" className={error ? "mistake" : "vh"}>
          {error}
        </p>
        <div className="look" data-last={looks || undefined}>
          {/* Two buttons, and not one with two names: a press belongs to the one that he saw. */}
          <Button key={looks ? "send" : "look"} type="submit" wide busy={busy} disabled={!ready}>
            {busy ? "One moment." : looks ? `Send ${formatGrid(amount)}` : "Look at it once more"}
          </Button>
          {looks ? (
            <Button look="word" className="ctr" disabled={busy || !ready} onClick={() => onLooks(false)}>
              Change it
            </Button>
          ) : null}
        </div>
      </Decide>
    </form>
  );
}

/** Where goes what his Macs earn: into the balance, or straight to his wallet each time. */
function Always({ earnings, wallet, again }: { earnings: OwnerEarnings; wallet: PayoutWallet; again: () => void }) {
  const [busy, setBusy] = React.useState(false);
  const [failed, setFailed] = React.useState(false);
  const [done, setDone] = React.useState(false);
  const to = earnings.goes_to === "wallet";
  const ready = useSettled(to); // the same button turns it back again
  // Nothing to ask of somebody who earns nothing, unless he has it sent: here is the one place to change that.
  if (!earnings.goes_to || (!to && earnings.earned.builds + earnings.waiting.builds + earnings.payable.builds === 0)) return null;
  const opens = earnings.paying_out;
  async function turn() {
    if (busy || !ready) return;
    setBusy(true);
    setFailed(false);
    try {
      await goes(to ? "balance" : "wallet");
      setDone(true);
      again();
    } catch {
      setFailed(true);
    } finally {
      setBusy(false);
    }
  }
  return (
    <section className="card" style={{ marginTop: 40, maxWidth: "52rem" }} data-testid="always">
      <h2 className="h3">{to ? "What your Mac earns goes to your wallet by itself." : "What your Mac earns stays here."}</h2>
      <p className="soft" style={{ marginTop: 6 }}>
        {to
          ? !opens
            ? "It waits for you until paying out opens. Keep it here instead, and it pays for your phones."
            : `It leaves as soon as there are ${formatGrid(opens.from)}${wallet.usable ? "" : `, from ${formatWhen(wallet.usable_at)} on`}. Keep it here instead, and it pays for your phones.`
          : "It pays for your phones, and you send of it what you like. You can also have it sent to your wallet by itself, each time: then it does not pay for phones."}
      </p>
      <p role="status" className={failed || done ? (failed ? "mistake" : "soft") : "vh"}>
        {failed ? "That did not work, and nothing has changed. Try again in a moment." : done ? "Done. It holds from now on." : ""}
      </p>
      <Button look="line" small busy={busy} onClick={turn} style={{ marginTop: 12 }}>
        {to ? "Keep it here" : "Always send it to my wallet"}
      </Button>
    </section>
  );
}

/** "1000500000000" → "1000.5", as he would write it. */
const plain = (units: string) => formatGrid(units).replace(/[^\d.]/g, "");

const STOPPED = "Nothing can be sent right now. Write to us, and we tell you why.";
const Nothing = () => (
  <p className="lead" style={{ marginTop: 14 }}>
    Nothing can be sent from here right now. Your GRID stay here, and pay for phones.
  </p>
);

/** What the ledger refuses after it has looked for the id: that press is over, and nothing went out for it. */
const REFUSED = new Map([
  ["send_open", "Something is on its way to your wallet already. Send the next one when it has arrived."],
  ["insufficient_credit", "There is less in your balance now. Nothing was sent."],
  ["too_little", "That is less than can be sent. Nothing was sent."],
  ["tokens_too_new", "Some of your GRID were bought lately and can be sent a little later. Nothing was sent."],
  ["daily_limit_reached", "So much cannot be sent today any more. Nothing was sent."],
  ["wallet_changed", "Your wallet has changed. Nothing was sent. Load this page again."],
  ["wallet_waits", "Your wallet is new, and nothing is sent to it yet. Nothing was sent."],
  ["account_frozen", STOPPED],
  ["payouts_stopped", STOPPED],
  ["other_content", "Your last try has arrived after all. You find it on this page."],
]);

/** Why there is no answer of the ledger. An earlier press may have arrived: so nothing is said about that. */
function inPlainWords(err: ApiError): string {
  return err.code === "owner_only" ? "Only the owner can send GRID from here to a wallet." : "That did not work. Try again in a moment.";
}
