"use client";

import * as React from "react";
import Link from "next/link";
import type { Route } from "next";
import { useRouter } from "next/navigation";

import { WorkspaceNotice } from "@/components/dashboard/workspace-notice";
import { WALLET } from "@/components/wallet/ping-wallet";
import { Button, ButtonLink, Fit, Foot, In, Out, short } from "@/design";
import { useApart } from "@/lib/home/apart";
import { goes } from "@/lib/home/keep";
import { clock, howLong, LITTLE, phonesOf } from "@/lib/phones";
import type { BalanceLine, OwnerWallet } from "@/lib/types";
import { useLate } from "@/lib/use-late";
import { useFresh } from "@/lib/use-while-seen";
import { useWorkspace, useWorkspaceLink } from "@/lib/use-workspace";
import { isStopped, pricePerMinute, sumOf, total, useWallet, type Sum, type Wallet } from "@/lib/wallet";
import { Books } from "./books";
import { Current, OpenOrders } from "./orders";
import { beside, booked, cameIn, isAhead, isOpen, isOver, onItsWay, useShop, type Shop, type TopUp } from "./shop";
import { dollars, worth } from "./words";

const Main = ({ children }: { children: React.ReactNode }) => (
  <main id="page" tabIndex={-1} className="io has-bar runs-out outline-none">
    {children}
    <Foot />
  </main>
);

/** What somebody has, in one number and with what it is made of; and below it everything that has changed it. */
export function Balance() {
  const { id, error, all } = useWorkspace();
  const router = useRouter();
  const link = useWorkspaceLink();
  React.useEffect(() => {
    // Whoever comes back from paying sees here what became of it.
    if (new URLSearchParams(window.location.search).has("topup")) return;
    // Both were parts of this page, and links to them are about.
    const to = { "#buy": "/balance/buy", "#wallet": "/balance/send" }[window.location.hash];
    if (to) router.replace(link(to) as Route);
    // eslint-disable-next-line react-hooks/exhaustive-deps -- only the address with which the page opened counts
  }, []);
  if (!id) {
    return (
      <Main>
        <section className="head">
          <div className="in1">
            <h1 className="vh">Balance</h1>
            {error ? <WorkspaceNotice error={error} /> : <p className="soft">One moment.</p>}
          </div>
        </section>
      </Main>
    );
  }
  return <Mine key={id} workspace={id} team={all.find((w) => w.id === id && !w.own)?.name} />;
}

/** When something last happened to an order: right now, while it is on its way. 0: it has come to nothing so far. */
function moment(t: TopUp, lines: BalanceLine[] = []): number {
  if (isOver(t) || t.state === "given_up") return 0;
  if (onItsWay(t)) return Infinity;
  return Math.max(Date.parse(t.created_at), ...lines.filter((l) => l.topup === t.id).map((l) => Date.parse(l.at)));
}

function Mine({ workspace, team }: { workspace: string; team?: string }) {
  const { shop, back, failed, sure, over, shut, close, again } = useShop(workspace);
  // The order that was cancelled on this page. The answer to that press is newer than the list.
  const [cancelled, setCancelled] = React.useState("");
  const notice = React.useRef<HTMLParagraphElement>(null);
  React.useEffect(() => {
    if (cancelled) notice.current?.focus(); // the button that he pressed is gone
  }, [cancelled]);

  const orders = shop?.topups ?? [];
  const moved = orders.map(cameIn).join();
  const read = useWallet();
  const { balance, setMoved } = read;
  React.useEffect(() => setMoved(moved), [setMoved, moved]);
  const lines = balance?.books.lines;
  const topups = orders
    .map((t) => (t.id === cancelled && t.state === "waiting" ? { ...t, state: "given_up" as const } : t))
    .map((t) => beside(t, balance, read.failed));
  const ahead = orders.some((t) => isAhead(t, lines));
  React.useEffect(() => {
    if (ahead) again(); // the rest of what there is to say about that payment
  }, [ahead, again]);
  const wallet = useFresh<OwnerWallet>(WALLET);

  // He is busy with the order to which something has happened last: his newest one, the one that he comes back from,
  // or one that this page has spoken of. An older one can be paid after a newer one is done. What became of any
  // other is in the history.
  const when = (t: TopUp) => moment(t, lines);
  const newest = topups[0];
  const here = topups.filter((t) => t.state !== "given_up" && !(isOver(t) && shut.includes(t.id)));
  const [current] = here
    .filter(
      (t) =>
        (t === newest && onItsWay(t)) ||
        t.id === cancelled ||
        over.has(t.id) ||
        (t.id === back && !topups.some((other) => when(other) > when(t))),
    )
    .sort((a, b) => (when(a) === when(b) ? 0 : when(b) - when(a)));
  const others = here.filter((t) => t !== current && (isOpen(t) || (isOver(t) && over.has(t.id))));
  const gone = topups.some((t) => t.state === "given_up" && (t.id === cancelled || (t === newest && t.id === back)));
  const closes = (id: string) => {
    close(id);
    document.getElementById("page")?.focus(); // the button that he pressed is gone
  };
  const changed = (id: string, canceled: boolean) => {
    if (canceled) setCancelled(id);
    again();
  };
  const sum = sumOf(read);
  const counted = balance && (balance.moved === moved || (current && String(booked(current, lines)) === current.added));
  const mac = read.macs?.length === 1 ? read.macs[0].name : undefined;
  return (
    <Main>
      <section className="head">
        <div className="in1">
          <p ref={notice} tabIndex={-1} role="status" className={gone ? "key mb-4 outline-none" : "vh"}>
            {gone ? "The order is cancelled. Nothing was charged." : ""}
            {/* Ping's page of it can still be there, and takes a payment. Whoever has cancelled it there has left it. */}
            {gone && cancelled ? " If the payment tab is still open, close it." : ""}
          </p>
          <p role="status" className={failed ? "key mb-4" : "vh"}>
            {failed ? "Your purchases cannot be read right now. Nothing is lost, and this page keeps trying." : ""}
          </p>
          {current ? (
            <Current
              key={current.id}
              workspace={workspace}
              top={current}
              sure={sure.has(current.id)}
              has={counted ? sum.all : null}
              changed={(yes) => changed(current.id, yes)}
              close={() => closes(current.id)}
            />
          ) : null}
          <OpenOrders workspace={workspace} topups={others} sure={sure} changed={changed} close={closes} />
          <h1 className="vh">Balance</h1>
          <Whose workspace={workspace} />
          <Has workspace={workspace} team={team} read={read} sum={sum} mac={mac} mine={wallet.value} shop={shop} failed={failed} />
        </div>
      </section>
      <Books
        read={read}
        topups={topups}
        shown={[current, ...others].map((t) => t?.id)}
        mac={mac}
        network={wallet.value?.network ?? read.earnings?.network}
      />
    </Main>
  );
}

/** Whoever has more than one balance chooses here. */
function Whose({ workspace }: { workspace: string }) {
  const { all } = useWorkspace();
  if (all.length < 2) return null;
  return (
    <nav aria-label="Balances" className="row" style={{ marginBottom: 14 }}>
      {all.map((w) => (
        <Link
          key={w.id}
          href={`/balance?${new URLSearchParams({ workspace: w.id })}` as Route}
          aria-current={w.id === workspace ? "true" : undefined}
          className={w.id === workspace ? "py-2 font-semibold no-underline" : "py-2 underline underline-offset-4"}
        >
          {w.own ? "My own" : w.name}
        </Link>
      ))}
    </nav>
  );
}

const grid = (nano: bigint) => `${short(nano)} GRID`;

function Has({
  workspace,
  team,
  read,
  sum,
  mac,
  mine,
  shop,
  failed,
}: {
  workspace: string;
  team?: string;
  read: Wallet;
  sum: Sum;
  mac?: string;
  mine?: OwnerWallet | null;
  shop: Shop | null;
  failed: boolean;
}) {
  const { balance, earnings } = read;
  const late = useLate(read.loading);
  const link = useWorkspaceLink();
  if (read.loading) {
    return (
      <p data-testid="balance" role="status" className="soft">
        {late ? "We cannot reach ioGrid. We try again by ourselves." : "One moment."}
      </p>
    );
  }
  const from = mac ?? "your computers";
  // Below nothing: money was given back after its GRID were used.
  const owes = balance !== null && total(balance) < 0n;
  const { all, bought, earned } = sum;
  const lines = balance?.books.lines ?? [];
  const given = lines.some((l) => l.kind === "grant");
  const test = lines.some((l) => l.test) || (mine ? mine.network !== "mainnet-beta" : earnings !== null && earnings.network !== "mainnet-beta");
  const both = !!earned && !!bought && bought > 0n;
  // An older server counts what is still on its way, and that cannot be used yet.
  const ready = !earned || earnings?.in_balance != null;
  const sells = !!shop && (shop.sells || shop.broken);
  const stopped = !!balance && isStopped(balance);
  const buys = (sells || (!shop && failed)) && !stopped;
  const sends = !!mine && !!(mine.wallet || mine.connects_ping) && all !== null && all > 0n && !stopped;
  // Nobody sends away what his open phone needs in the next minutes: then more of it comes first.
  const onlyEarns = !!earned && !both && ready && !(buys && balance && runs(balance).low);
  const usd = all !== null && all > 0n ? worth(all, shop) : null;
  return (
    <div data-testid="balance">
      {all === null ? (
        <p role="alert" className="key">
          {balance === null
            ? "Your balance does not answer right now. Your GRID are safe, and we ask again."
            : "What you earned does not answer right now, so there is no sum. Nothing of it is lost, and we ask again."}
        </p>
      ) : owes ? (
        <p role="status" className="key">
          A payment was given back after its GRID were used. The next {grid(-all)} you buy fill this up first.
        </p>
      ) : (
        <div className="eqs">
          <p className="eqn a">
            <Fit nano={all} data-testid="available" />
            <span className="lb">{ready && !stopped ? (team ? `GRID, for all of ${team}` : "GRID, yours to use") : "GRID"}</span>
          </p>
          {both ? (
            <>
              <span className="sg s0" aria-hidden="true">
                =
              </span>
              <p className="eqn">
                <Fit nano={bought} />
                <span className="lb">{given ? "bought or given, still here" : "bought, still here"}</span>
              </p>
              <span className="sg" aria-hidden="true">
                +
              </span>
              <p className="eqn">
                <Fit nano={earned} />
                <span className="lb">{ready ? `earned by ${from}, still here` : `earned by ${from}, and not here yet`}</span>
              </p>
            </>
          ) : null}
        </div>
      )}
      <Says workspace={workspace} read={read} sum={sum} mine={mine} from={from} />
      <div className="row" style={{ marginTop: "1.75rem" }}>
        {onlyEarns && sends ? (
          <>
            <ButtonLink href={link("/balance/send")}>Send to my wallet</ButtonLink>
            <ButtonLink look="line" href={phonesOf(workspace)}>
              Use them for a phone
            </ButtonLink>
            {buys ? (
              <ButtonLink look="word" href={link("/balance/buy")}>
                Buy GRID
              </ButtonLink>
            ) : null}
          </>
        ) : (
          <>
            {buys ? <ButtonLink href={link("/balance/buy")}>Buy GRID</ButtonLink> : null}
            {sends ? (
              <ButtonLink look="line" href={link("/balance/send")}>
                Send
              </ButtonLink>
            ) : null}
          </>
        )}
        {shop?.vpn_month && !stopped ? (
          <ButtonLink plain look="word" href={link("/balance/vpn")}>
            A month of the VPN
          </ButtonLink>
        ) : null}
        {usd !== null || test ? (
          <p className="soft">
            {usd !== null ? `${dollars(usd, shop!.currency)}. ` : ""}
            {test ? "Test money: it pays here, and is not real money yet." : ""}
          </p>
        ) : null}
      </div>
      <Coming read={read} sum={sum} from={from} />
      {!team && earnings?.goes_to === "wallet" && mine?.wallet ? <Keeps from={mac ?? "your Mac"} again={read.again} /> : null}
    </div>
  );
}

/** What is set aside for what is open now, how many minutes all of it lasts, and whether that is little. */
function runs(balance: NonNullable<Wallet["balance"]>) {
  const { books, now } = balance;
  const has = total(balance);
  const held = has - BigInt((now ?? books).available);
  const price = pricePerMinute(balance);
  const lasts = now?.minutes?.open != null ? BigInt(now.minutes.open) : price > 0n ? has / price : undefined;
  return { held, lasts, low: held > 0n && lasts !== undefined && lasts < LITTLE };
}

/** What there is to know about the number: only what is so right now. */
function Says({
  workspace,
  read,
  sum,
  mine,
  from,
}: {
  workspace: string;
  read: Wallet;
  sum: Sum;
  mine?: OwnerWallet | null;
  from: string;
}) {
  const { balance, earnings, own } = read;
  const apart = useApart(read, sum);
  if (!balance) return null;
  const { books, now } = balance;
  const has = total(balance);
  const { held, lasts, low } = runs(balance);
  const says: React.ReactNode[] = [];
  if (isStopped(balance)) {
    says.push(
      <p key="frozen" role="alert" className="needs bad">
        Your GRID cannot be used right now. <Link href={"/help" as Route}>Write to us</Link>, and we tell you why.
      </p>,
    );
  }
  if (low) {
    says.push(
      <p key="low" role="status" data-testid="low" className="needs">
        {lasts ? `Your GRID are enough for ${howLong(lasts)} more.` : "Your GRID are nearly used up."} A phone is paused when
        they are used up, and goes on when you have more.
      </p>,
    );
  }
  if (held > 0n && has > 0n) {
    says.push(
      <p key="held" data-testid="held" className="soft">
        {grid(held)} of them are set aside for what is open now. They are still yours: only its minutes are taken off, and the
        rest is free again up to a minute after it ends.
        {now ? "" : " Its minutes are not taken off yet: they cannot be read right now."}
      </p>,
    );
  }
  if (apart) {
    says.push(
      <p key="apart" className="soft">
        What is on its way stands apart from now on, so the number is smaller. Nothing is lost.
      </p>,
    );
  }
  if (!own && earnings && earnings.earned.builds > 0) {
    says.push(
      <p key="elsewhere" data-testid="elsewhere" className="soft">
        What {from} earned is yours alone, so it is not in this number. <OwnBalance not={workspace} />
      </p>,
    );
  }
  if (mine?.wallet && !mine.wallet.usable && has > 0n) {
    says.push(
      <p key="new" className="soft">
        Your wallet is new. For your safety nothing is sent to it before {clock(mine.wallet.usable_at)}.
      </p>,
    );
  }
  if (read.failed) {
    says.push(
      <p key="old" role="status" className="soft">
        {read.at ? `This was so at ${clock(read.at)}. ` : ""}We cannot reach ioGrid right now, and try again.
      </p>,
    );
  }
  return says.length ? <div style={{ marginTop: 14, display: "grid", gap: 8 }}>{says}</div> : null;
}

function OwnBalance({ not }: { not: string }) {
  const { all } = useWorkspace();
  const own = all.find((w) => w.own && w.id !== not);
  return own ? <Link href={`/balance?${new URLSearchParams({ workspace: own.id })}` as Route}>See your own balance</Link> : null;
}

/** What his Macs have earned and what is not in the number yet, or never will be. */
function Coming({ read, sum, from }: { read: Wallet; sum: Sum; from: string }) {
  const { earnings, own } = read;
  if (!own || !earnings || sum.earned === undefined) return null;
  const waiting = BigInt(earnings.waiting.amount);
  const payable = BigInt(earnings.payable.amount);
  const leaves = BigInt(earnings.in_payout.amount);
  const held = BigInt(earnings.held.amount);
  const here = earnings.goes_to !== "wallet" && earnings.in_balance != null;
  if (waiting + payable + leaves + held <= 0n) return null;
  return (
    <div style={{ marginTop: 20, display: "grid", gap: 6 }}>
      {waiting > 0n ? (
        <p className="key come" data-testid="coming">
          <In />
          <span>
            <b>+{short(waiting)}</b> on its way {here ? `from ${from}` : `from ${from} to your wallet`}. It waits a little
            first, in case somebody gets their money back.
          </span>
        </p>
      ) : null}
      {payable > 0n ? (
        <p className="key come" data-testid="late">
          <In />
          <span>
            <b>+{short(payable)}</b> {here ? "not in your balance yet" : "not in your wallet yet"}. It comes by itself
            {here ? "; if that takes more than an hour, we are looking at the Mac it comes from." : "."}
          </span>
        </p>
      ) : null}
      {leaves > 0n ? (
        <p className="key come">
          <Out />
          <span>
            <b>{short(leaves)}</b> on the way to your wallet right now.
          </span>
        </p>
      ) : null}
      {held > 0n ? <p className="soft">{grid(held)} are held back while an account is looked at. They are not in the number.</p> : null}
    </div>
  );
}

/** What he earns goes to his own wallet: here he turns that round. */
function Keeps({ from, again }: { from: string; again: () => void }) {
  const [busy, setBusy] = React.useState(false);
  const [failed, setFailed] = React.useState(false);
  async function keep() {
    if (busy) return;
    setBusy(true);
    setFailed(false);
    try {
      await goes("balance");
      again();
    } catch {
      setFailed(true);
    } finally {
      setBusy(false);
    }
  }
  return (
    <div className="card upd wch" data-testid="goes-to-wallet">
      <div>
        <h2 className="h3">What {from} earns goes to your wallet.</h2>
        <p className="soft">Keep it here from now on, and it pays for your phones. What is in your wallet stays there.</p>
        <p role="alert" className={failed ? "mistake" : "vh"}>
          {failed ? "That did not work, and nothing has changed. Try again in a moment." : ""}
        </p>
      </div>
      <Button look="line" small busy={busy} onClick={keep}>
        Keep it here
      </Button>
    </div>
  );
}
