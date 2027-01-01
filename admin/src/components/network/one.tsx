"use client";

import * as React from "react";
import Link from "next/link";
import type { Route } from "next";

import { Button, ButtonLink, Facts, Head, Machine, Section, Trouble } from "@/design";
import { useNow } from "@/lib/look";
import { ago, count, sentence, when } from "@/lib/words";

import { writeTo } from "../asked/people";
import { Done } from "../cases";
import type { Program } from "../macs/macs";
import { pageOf, pageOfMac } from "../people/find";
import { both, does, type Of, pageOfComputer, placeName, useAccounts, useComputers, useConnections, useOrders, whose } from "./data";
import { Again, bytes, Connections, duration, namesOf, Orders, Who } from "./network";
import { StopComputer } from "./stop";
import { earlierStops, stoppedWhen, StopVpn, useVpnStop, vpnOf } from "./stop-vpn";

/** One computer: what it is, what it does, who is on it now and who was. */
export function OneComputer({ id }: { id: string }) {
  const now = useNow();
  const { all, looks } = useComputers();
  const accounts = useAccounts();
  const [asks, setAsks] = React.useState(false);
  const [says, setSays] = React.useState<string | null>(null);
  const c = all?.find((one) => one.id === id);
  const failed = looks.find((l) => l.error)?.error;
  const owner = c?.owner && whose(accounts.data?.accounts, c.owner);
  return (
    <>
      <Head
        title={
          c ? (
            <span className="withos">
              <Machine platform={c.platform} name={c.name} model={c.model} />
              {c.name}
            </span>
          ) : all ? "A computer that is not in the list" : "A computer"
        }
        lead={c ? `${c.place ? `${c.place}. ` : ""}${c.there ? "It is there now." : `It is not there. Seen ${ago(c.seen, now)}.`}${c.program?.stopped_at ? " We have stopped it: it gets nothing new." : ""}` : all ? id : "It is being looked at."}
        back={{ href: "/network", word: "Network" }}
      >
        <div className="row">
          <ButtonLink href={pageOfMac(id)} look="line">
            Settings and earnings
          </ButtonLink>
          {c?.program ? (
            <Button look="line" onClick={() => setAsks(true)}>
              {c.program.stopped_at ? "Let it work again" : "Stop this computer"}
            </Button>
          ) : null}
        </div>
      </Head>
      <div className="sec end">
        {says ? <Done>{says}</Done> : null}
        {failed ? <Trouble>Not all of it could be loaded: {failed}</Trouble> : null}
        {c ? (
          <Facts
            facts={[
              c.program?.stopped_at
                ? { name: "Stopped by us", value: when(c.program.stopped_at), bad: true }
                : { name: "Does for others now", value: does(c).join(", ") || "nothing" },
              c.program?.stopped_at ? { name: "Why", value: sentence(c.program.stopped_why ?? "") } : null,
              c.program?.like_stopped ? { name: "May be one that we stopped", value: <LikeStopped {...c.program.like_stopped} />, bad: true } : null,
              c.offer?.cannot_build ? { name: "Takes no builds, because", value: c.offer.cannot_build, bad: true } : null,
              c.version ? { name: "Version of ioGrid", value: c.version } : null,
              c.owner ? { name: "Belongs to", value: <Link href={pageOf({ user: c.owner }) as Route}>{owner ? owner.mail : `a person, ${c.owner.slice(0, 8)}`}</Link> } : null,
              c.vpn && { name: "Carries the VPN since", value: when(c.vpn.since) },
              c.vpn && { name: "VPN connections, now and in 24 hours", value: `${c.vpn.active ?? c.vpn.open} and ${c.vpn.connections_24h}` },
              c.vpn && { name: "Went through this month", value: bytes(both(c.vpn.month_bytes_in, c.vpn.month_bytes_out)) },
              c.offer && { name: "Orders in 30 days", value: `${c.offer.orders_month}, for ${duration(c.offer.seconds_month)}` },
              { name: "Number", value: id },
            ]}
          />
        ) : null}
        <Did of={{ machine: id }} without="computer" now={now} names={namesOf(all)} accounts={accounts} />
      </div>
      <StopComputer
        ask={asks && c?.program ? { name: c.name, program: c.program } : null}
        onClose={() => setAsks(false)}
        onDone={(so) => {
          setAsks(false);
          setSays(so);
          void Promise.all(looks.map((l) => l.again()));
        }}
      />
    </>
  );
}

/** Two computers of one home have one address too, so nobody but a person can say whether it is the same. */
function LikeStopped({ provider_id, name, stopped_at, stopped_why, same_name, same_address }: NonNullable<Program["like_stopped"]>) {
  const same = [same_name ? "name" : "", same_address ? "internet address" : ""].filter(Boolean).join(" and the same ");
  return (
    <>
      <Link href={pageOfComputer(provider_id) as Route}>{name}</Link>, stopped {when(stopped_at)}. It has the same owner and the same {same}. We wrote then: {sentence(stopped_why)}
    </>
  );
}

/** One customer: who it is, over which computers it went, and what it has ordered. */
export function OneCustomer({ id }: { id: string }) {
  const now = useNow();
  const { all, looks, network } = useComputers();
  const accounts = useAccounts();
  const account = whose(accounts.data?.accounts, id);
  const vpn = network.data?.customers.find((c) => c.id === id || c.id === account?.user || account?.workspaces?.includes(c.id));
  const of = accounts.data || accounts.error ? vpnOf(accounts, id) : null;
  const stop = useVpnStop(of);
  const before = earlierStops(stop, accounts.data?.accounts);
  const [says, setSays] = React.useState<string | null>(null);
  const failed = accounts.error ?? looks.find((l) => l.error)?.error ?? stop.error;
  return (
    <>
      <Head
        title={account?.mail ?? `Customer ${id.slice(0, 8)}`}
        lead={
          account
            ? `Has an account since ${when(account.since)}.${account.leaving ? " Closes the account." : ""}`
            : accounts.data
              ? of?.unsure
                ? "Is not among the newest accounts, which are all that this page knows."
                : "Has no account here: the VPN app knows its phone only by this number."
              : "It is being looked at."
        }
        back={{ href: "/network", word: "Network" }}
      >
        <div className="row">
          {account ? (
            <>
              <ButtonLink href={pageOf({ user: account.user, workspace: account.workspaces?.[0] })} look="line">
                Balance and computers
              </ButtonLink>
              <a className="btn line" href={writeTo(account.mail)}>
                Write to them
              </a>
            </>
          ) : null}
          <StopVpn of={stop} onDone={setSays} />
        </div>
      </Head>
      <div className="sec end">
        {says ? <Done key={says}>{says}</Done> : null}
        {failed ? <Trouble>Not all of it could be loaded: {failed}</Trouble> : null}
        <Facts
          facts={[
            stop.stop && { name: "VPN stopped by us", value: `${stoppedWhen(stop.stop, accounts.data?.accounts)}${stop.whole ? "" : ", but not for all of their numbers: stop it again"}`, bad: true },
            stop.stop && { name: "Why", value: sentence(stop.stop.reason ?? "") },
            before.length ? { name: "VPN stopped before", value: before.map((s) => <div key={s}>{s}</div>) } : null,
            account && { name: "Signed in", value: account.last ? ago(account.last, now) : "not now" },
            account && (account.workspaces?.length ?? 0) > 1 ? { name: "Workspaces", value: account.workspaces!.length } : null,
            vpn && { name: "VPN connections this month", value: `${vpn.connections_month}, ${count(vpn.open, "is", "are")} open` },
            vpn && { name: "Went through this month", value: bytes(both(vpn.month_bytes_in, vpn.month_bytes_out)) },
            vpn?.regions?.length ? { name: "Went out in", value: vpn.regions.map(placeName).join("; ") } : null,
            { name: "Number", value: id },
          ]}
        />
        <Did of={{ customer: id }} without="customer" now={now} names={namesOf(all)} accounts={accounts} />
      </div>
    </>
  );
}

interface DidProps {
  of: Of;
  without: "customer" | "computer";
  now: number;
  names: Map<string, string>;
  accounts: ReturnType<typeof useAccounts>;
}

function Did({ of, now, ...list }: DidProps) {
  const connections = useConnections(of), orders = useOrders(of);
  const common = { now, names: list.names, without: list.without, accounts: list.accounts.data?.accounts };
  return (
    <>
      <Section title="VPN connections" className="after" more={<Again onClick={() => void connections.again()} />}>
        {connections.error ? <Trouble>The connections could not be loaded: {connections.error}</Trouble> : null}
        {connections.data ? <Connections {...common} all={connections.data.connections} none="There was none." /> : null}
        {connections.data?.more ? <p className="soft">These are the newest. There were more before them.</p> : null}
      </Section>
      <Section title="Orders" more={<Again onClick={() => void orders.again()} />}>
        {orders.error ? <Trouble>The orders could not be loaded: {orders.error}</Trouble> : null}
        {orders.data ? <Orders {...common} all={orders.data.orders} none="There was none." /> : null}
        {orders.data?.more ? <p className="soft">These are the newest. There were more before them.</p> : null}
      </Section>
    </>
  );
}

export { Who };
