"use client";

import * as React from "react";
import Link from "next/link";
import type { Route } from "next";

import { atMost, Big, Button, ButtonLink, Facts, Head, Section, Trouble } from "@/design";
import { formatGrid } from "@/lib/grid";
import { read, useLook, useNow } from "@/lib/look";
import { ago, when } from "@/lib/words";

import { writeTo } from "../asked/people";
import { Done } from "../cases";
import { macLine } from "../macs/list";
import { idOf, nameOf, useMacs } from "../macs/macs";
import { useBalances } from "../money/balances";
import { Give, Stop, TakeBack } from "../money/give";
import { Happened, type History } from "../money/happened";
import { RefundSheet } from "../money/refund";
import { useAccounts } from "../network/data";
import { earlierStops, stoppedWhen, StopVpn, useVpnStop, vpnOf } from "../network/stop-vpn";
import { pageOfMac, recall } from "./find";
import { TheirData } from "./their-data";

/** Whose history somebody opens is written down, so this looks once and after each step, and not every half a minute. */
const NEVER = 2 ** 31 - 1;

/**
 * A person: the balance, what happened, the Macs, and what one of us can do about it. The mail address is known here
 * only right after somebody has searched for it: the address of this page has only numbers.
 */
export function Person({ user, balance }: { user?: string; balance?: string }) {
  const [known, setKnown] = React.useState<ReturnType<typeof recall>>();
  React.useEffect(() => setKnown(recall(user, balance)), [user, balance]);
  const title = known?.mail ?? (user ? "A person" : "A balance");
  return (
    <>
      <Head
        title={title}
        lead={
          known
            ? `${known.user ? `Here since ${when(known.since)}. ` : ""}${known.invited ? "Is invited." : "Is not on the list of the invited."}`
            : user
              ? "To see the address, search for it: this page does not keep it."
              : "Whose it is does not stand here. Search for the address of its owner: that page has the balance too."
        }
        back={{ href: "/people", word: "People" }}
      >
        {known ? (
          <a className="btn line" href={writeTo(known.mail)}>
            Write to them
          </a>
        ) : null}
      </Head>
      <div className="sec end">
        {balance ? <Balance key={balance} balance={balance} user={user} /> : <Macs user={user!} alone />}
        {user ? <TheirData key={user} user={user} /> : null}
      </div>
    </>
  );
}

function Balance({ balance, user }: { balance: string; user?: string }) {
  const history = useLook(() => read<History>(`/api/v1/admin/credit/accounts/${encodeURIComponent(balance)}/balance`), NEVER);
  const balances = useBalances();
  const accounts = useAccounts();
  const vpn = useVpnStop(accounts.data || accounts.error ? vpnOf(accounts, user, balance) : null);
  const now = useNow();
  const [done, setDone] = React.useState<{ key: number; says: string }[]>([]);
  const [build, setBuild] = React.useState<string | null>(null);
  const account = balances.data?.accounts.find((a) => a.workspace_id === balance);
  const holds = balances.data?.open_holds.filter((h) => h.workspace_id === balance) ?? [];
  const again = () => void Promise.all([history.again(), balances.again()]);
  const said = (says: string) => {
    setDone((all) => [...all, { key: all.length, says }]);
    again();
  };
  const h = history.data;
  // The list of the balances names every stopped one, so it knows this too when the history cannot be read.
  const stopped = h && !(history.error && balances.data) ? h.frozen : !!account?.frozen_at;
  const unused = h && h.lines.length === 0 && h.available === "0" && h.reserved === "0";
  const common = { balance, onDone: said, onNot: again };

  return (
    <div className="two rg first">
      <div>
        <Section
          title="Balance"
          more={
            <Button look="word" onClick={again}>
              Look again
            </Button>
          }
        >
          {history.error ? <Trouble>The balance could not be loaded: {history.error}</Trouble> : null}
          {h ? (
            <>
              <p className="num" data-testid="balance">
                <Big nano={BigInt(h.available)} /> <span className="unit">GRID</span>
              </p>
              <p className="soft">
                {/* The large number is cut after two decimals. */}
                {formatGrid(h.available) === `${atMost(BigInt(h.available)).replace("−", "-")} GRID` ? "" : `Exactly ${formatGrid(h.available)}. `}
                {h.reserved === "0" ? "Nothing is held." : `${formatGrid(h.reserved)} more are held for what runs now.`} Looked at {ago(history.at ?? undefined, now)}.
              </p>
              {unused ? (
                <Trouble>Nothing has ever happened with a balance of this number. Check the number: nobody else does.</Trouble>
              ) : null}
            </>
          ) : history.error ? null : (
            <p className="soft none">It is being looked at.</p>
          )}
          {stopped ? (
            <p style={{ marginTop: 8 }}>
              <b style={{ color: "var(--bad)" }}>It is stopped{account?.frozen_at ? ` since ${when(account.frozen_at)}` : ""}.</b> {account?.frozen_why}
            </p>
          ) : null}
          {vpn.stop ? (
            <p style={{ marginTop: 8 }}>
              <b style={{ color: "var(--bad)" }}>The VPN is stopped since {stoppedWhen(vpn.stop, accounts.data?.accounts)}.</b> {vpn.stop.reason}
              {vpn.whole ? "" : " It is not stopped for all of their numbers: stop it again."}
            </p>
          ) : null}
          {earlierStops(vpn, accounts.data?.accounts).map((s) => (
            <p key={s} className="soft" style={{ marginTop: 8 }}>
              The VPN was stopped before: {s}
            </p>
          ))}
          {vpn.error ? <Trouble>Whether the VPN is stopped could not be loaded: {vpn.error}</Trouble> : null}
        </Section>
      </div>
      <div className="side">
        <Section title="Give GRID back">
          <Give {...common} />
          <div className="row" style={{ marginTop: 24 }}>
            <TakeBack {...common} />
            {h || history.error || balances.data ? <Stop stopped={stopped} {...common} /> : null}
            <StopVpn of={vpn} onDone={said} />
          </div>
          {/* Below, so that no button goes away from under a finger. */}
          <ul className="list bare" aria-live="polite">
            {done.map(({ key, says }) => (
              <li key={key} className="stk1">
                <Done>{says}</Done>
              </li>
            ))}
          </ul>
        </Section>
        {user ? <Macs user={user} /> : null}
      </div>
      <div>
        {holds.length ? (
          <Section title="What holds GRID now">
            <ul className="list">
              {holds.map((hold) => (
                <li key={hold.build_id} className="stk1">
                  <div className="w">
                    <b>
                      {hold.phone_id ? "A phone" : "A build"}, {formatGrid(hold.reserved)}
                    </b>
                    <span>
                      Since {ago(hold.created_at, now)}. {hold.build_id}
                    </span>
                  </div>
                  <Button small look="line" about={`of ${hold.build_id}`} onClick={() => setBuild(hold.build_id)}>
                    Give the GRID back
                  </Button>
                </li>
              ))}
            </ul>
          </Section>
        ) : null}
        {h ? (
          <Section title="What happened">
            <Happened lines={h.lines} />
          </Section>
        ) : null}
        <Facts
          className="numbers"
          facts={[
            account?.earned && account.earned !== "0" ? { name: "Came in as earned, in all", value: formatGrid(account.earned) } : null,
            { name: "Number of the balance", value: balance },
            user ? { name: "Number of the person", value: user } : null,
          ]}
        />
      </div>
      <RefundSheet
        build={build}
        onClose={() => setBuild(null)}
        onDone={(says) => {
          setBuild(null);
          said(says);
        }}
      />
    </div>
  );
}

/** What somebody has with us, as far as one of us can see it: never what is on a phone. */
function Macs({ user, alone }: { user: string; alone?: boolean }) {
  const look = useMacs();
  const owned = look.data?.macs.filter((m) => m.ownerUserId?.value === user);
  return (
    <>
      <Section title="Macs">
        {look.error ? <Trouble>The Macs could not be loaded: {look.error}</Trouble> : null}
        {owned?.length === 0 ? <p className="soft none">None{look.data?.more ? " among those that can be named at once" : ""}.</p> : null}
        <ul className="list">
          {owned?.map((mac) => (
            <li key={idOf(mac)} className="stk1">
              <div className="w">
                <b>
                  <Link href={pageOfMac(idOf(mac)) as Route}>{nameOf(mac)}</Link>
                </b>
                <span>{macLine(mac)}</span>
              </div>
              <ButtonLink small look="line" href={pageOfMac(idOf(mac))} about={nameOf(mac)}>
                Open
              </ButtonLink>
            </li>
          ))}
        </ul>
      </Section>
      {alone ? (
        <>
          <Section title="Balance">
            <p className="soft none">A Mac names its owner by a number, and the balance has another one. Search for the address: then both stand on one page.</p>
          </Section>
          <Facts className="numbers" facts={[{ name: "Number of the person", value: user }]} />
        </>
      ) : null}
    </>
  );
}
