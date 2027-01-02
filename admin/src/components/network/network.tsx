"use client";

import * as React from "react";
import Link from "next/link";
import type { Route } from "next";

import { Button, ButtonLink, Details, Facts, Head, Input, Machine, Section, Trouble } from "@/design";
import { formatBytes } from "@/lib/format";
import { useNow } from "@/lib/look";
import { ago, count } from "@/lib/words";

import {
  type Account, both, type Computer, type Connection, does, kindName, type Network as Net, pageOfComputer, pageOfCustomer, placeName, type Refusal, type UsedUp, useAccounts,
  useComputers, useConnections, useOrders, useUsedUp, useVpnDays, useWorkDays, type VpnCustomer, whose, type WorkOrder,
} from "./data";
import { Done } from "../cases";
import { Days } from "./days";
import { Stopped, StopNetwork } from "./stop-network";
import { Table } from "./table";

/** So many rows a table shows before somebody asks for all. */
const FIRST = 12;

export const bytes = (n: number | null) => (n === null ? <span className="soft">not measured</span> : formatBytes(n));

/** The network: who provides, who uses it, and what goes through. */
export function Network() {
  const now = useNow();
  const { all, looks, network } = useComputers();
  const accounts = useAccounts();
  const connections = useConnections(OPEN);
  const orders = useOrders(OPEN);
  const failed = looks.find((l) => l.error)?.error;
  const names = namesOf(all);
  return (
    <>
      <Head title="Network" lead="Who provides, who uses it, and what goes through.">
        <div className="row">
          <ButtonLink href="/network/service" look="line">
            How the service does
          </ButtonLink>
          <ButtonLink href="/network/reports" look="line">
            Reports
          </ButtonLink>
          <ButtonLink href="/network/misuse" look="line">
            Reports of misuse
          </ButtonLink>
          <ButtonLink href="/network/log" look="line">
            What administrators did
          </ButtonLink>
        </div>
      </Head>
      <div className="sec end">
        {failed ? <Trouble>Not all of it could be loaded: {failed}</Trouble> : null}
        <Now all={all} network={network.data} orders={orders.data} />
        <Flow />
        <Computers all={all} now={now} />
        <Section
          title="Connected to the VPN now"
          more={<Again onClick={() => void connections.again()} />}
        >
          {connections.error ? <Trouble>The connections could not be loaded: {connections.error}</Trouble> : null}
          {connections.data ? <Connections all={connections.data.connections} names={names} accounts={accounts.data?.accounts} now={now} none="Nobody is connected." /> : <Wait of={connections} />}
        </Section>
        <Section title="Work that runs or waits now" more={<Again onClick={() => void orders.again()} />}>
          {orders.error ? <Trouble>The orders could not be loaded: {orders.error}</Trouble> : null}
          {orders.data ? <Orders all={orders.data.orders} names={names} accounts={accounts.data?.accounts} now={now} none="Nothing runs and nothing waits." /> : <Wait of={orders} />}
        </Section>
        <ManyNew now={now} />
        <Section title="Customers" more={accounts.data ? <span className="soft">{count(accounts.data.accounts.length, "account")}{accounts.data.more ? " or more" : ""}</span> : null}>
          {accounts.error ? <Trouble>The accounts could not be loaded: {accounts.error}</Trouble> : null}
          {network.data && (accounts.data || accounts.error) ? <Customers network={network.data} accounts={accounts.data?.accounts ?? []} now={now} /> : <Wait of={network} />}
        </Section>
      </div>
    </>
  );
}

const OPEN = { open: "yes" } as const;

const Wait = ({ of }: { of: { error: string | null } }) => (of.error ? null : <p className="soft none">It is being looked at.</p>);

export const Again = ({ onClick }: { onClick: () => void }) => (
  <Button look="word" onClick={onClick}>
    Look again
  </Button>
);

export const namesOf = (all: Computer[] | null) => new Map((all ?? []).map((c) => [c.id, c.name]));

function Now({ all, network, orders }: { all: Computer[] | null; network: Net | null; orders: { orders: WorkOrder[]; more: boolean } | null }) {
  const there = all?.filter((c) => c.there) ?? [];
  const month = network && both(sum(network.machines.map((m) => m.month_bytes_in)), sum(network.machines.map((m) => m.month_bytes_out)));
  return (
    <Facts
      className="cols"
      facts={[
        all && { name: "Computers that are there now", value: `${there.length} of ${all.length}` },
        network && { name: "Of them carry the VPN", value: network.machines.filter((m) => m.online).length },
        all && { name: "Countries with the VPN", value: new Set(there.filter((c) => c.vpn?.online).map((c) => c.place.split(",")[0])).size },
        network && { name: "Customers with an open VPN connection", value: network.customers.filter((c) => c.open).length },
        network && { name: "Customers of the VPN this month", value: network.customers.length },
        network && { name: "Went through the VPN this month", value: bytes(month) },
        orders && { name: "Orders that run or wait", value: `${orders.orders.length}${orders.more ? " or more" : ""}` },
      ]}
    />
  );
}

/** Undefined when nothing was measured at all. */
const sum = (all: (number | undefined)[]) => all.reduce((a, b) => (a === undefined ? b : a + (b ?? 0)), undefined);

function Flow() {
  const vpn = useVpnDays(), work = useWorkDays();
  return (
    <Section title="The last 30 days" className="after">
      {vpn.error ? <Trouble>The days of the VPN could not be loaded: {vpn.error}</Trouble> : null}
      {work.error ? <Trouble>The days of the orders could not be loaded: {work.error}</Trouble> : null}
      <div className="charts">
        {vpn.data ? (
          <>
            <Days title="VPN traffic" days={vpn.data.days.map((d) => ({ day: d.day, value: d.bytes_in + d.bytes_out }))} words={formatBytes} />
            <Days title="VPN connections" days={vpn.data.days.map((d) => ({ day: d.day, value: d.connections }))} words={(n) => n.toLocaleString("en-US")} />
            {vpn.data.refusals ? <Days title="Asked for the VPN and did not get it" days={vpn.data.refusals.map((r) => ({ day: r.day, value: r.times }))} words={(n) => n.toLocaleString("en-US")} /> : null}
          </>
        ) : null}
        {work.data ? <Days title="Orders of builds and programs" days={work.data.days.map((d) => ({ day: d.day, value: d.orders }))} words={(n) => n.toLocaleString("en-US")} /> : null}
        {work.data ? <Days title="Orders that failed" days={work.data.days.map((d) => ({ day: d.day, value: d.failed }))} words={(n) => n.toLocaleString("en-US")} /> : null}
      </div>
      {vpn.data?.refusals?.length ? <Refused all={vpn.data.refusals} /> : null}
    </Section>
  );
}

/** Why a phone got no connection. */
export const NO: Record<string, string> = {
  no_peer: "no computer was there",
  no_kind: "no computer of the kind that was asked for was there",
  share_used: "the free share of the month was used up",
  balance_empty: "the balance of somebody signed in was empty",
  account_frozen: "we have stopped the account",
  too_many_new: "too many new numbers came from the same network at once",
  network_stopped: "we have stopped new free numbers from the network",
  internal_error: "a fault of ours",
};

/** Where and why somebody asked for the VPN and did not get it, the most frequent first. */
function Refused({ all }: { all: Refusal[] }) {
  const sums = new Map<string, Refusal>();
  for (const r of all) {
    const key = `${r.region} ${r.why}`;
    sums.set(key, { ...r, times: (sums.get(key)?.times ?? 0) + r.times });
  }
  return (
    <Details title="Where and why somebody did not get the VPN">
      <Table label="Did not get the VPN" heads={["Place", "Why", "Times"]} ends={1}>
        {[...sums.values()].sort((a, b) => b.times - a.times).map((r) => (
          <tr key={`${r.region} ${r.why}`} data-testid="refusal">
            <th scope="row">{placeName(r.region) || "a place that we do not have"}</th>
            <td>{NO[r.why] ?? r.why.replace(/_/g, " ")}</td>
            <td className="n">{r.times.toLocaleString("en-US")}</td>
          </tr>
        ))}
      </Table>
    </Details>
  );
}

/** The networks that a program may make numbers in. Many people can share one address as well, so a person decides whether to stop it. */
function ManyNew({ now }: { now: number }) {
  const seen = useUsedUp();
  const [ask, setAsk] = React.useState<string | null>(null);
  const [says, setSays] = React.useState<string | null>(null);
  const done = (what: string) => {
    setAsk(null);
    setSays(what);
    void seen.again();
  };
  const stops = seen.data?.stops;
  return (
    <Section title="Many new numbers from one network" more={<Again onClick={() => void seen.again()} />}>
      {says ? <Done>{says}</Done> : null}
      {seen.error ? <Trouble>The networks could not be loaded: {seen.error}</Trouble> : null}
      {seen.data ? <Networks all={seen.data.networks} more={seen.data.more} now={now} stopped={stops?.map((s) => s.network)} onStop={setAsk} /> : <Wait of={seen} />}
      {stops?.length ? <Stopped all={stops} now={now} onDone={done} /> : null}
      {stops ? (
        <p style={{ marginTop: 12 }}>
          <Button small look="line" onClick={() => setAsk("")}>
            Stop another network
          </Button>
        </p>
      ) : null}
      <StopNetwork ask={ask} onClose={() => setAsk(null)} onDone={done} />
    </Section>
  );
}

const networkName = (n: UsedUp) => (n.of === "month" ? "The code of a month" : n.of === "unknown" ? "All whose network nobody can tell" : n.network);

interface NetworksProps {
  all: UsedUp[];
  more: boolean;
  now: number;
  /** Undefined: the service does not know how to stop one. */
  stopped?: string[];
  onStop: (network: string) => void;
}

function Networks({ all, more: others, now, stopped, onStop }: NetworksProps) {
  const { rows, more } = useSome(all);
  return (
    <>
      <p className="soft">
        Each new number has a free share, and one network can bring only so many at once. Whoever brought as many, also over days, is here until a day after the last one. It is
        counted anew when the service starts again.
      </p>
      {all.length ? (
        <Table label="Many new numbers from one network" heads={["Network", "First one", "Last one", "New numbers", "Turned away", "New free ones"]} ends={3}>
          {rows.map((n) => (
            <tr key={`${n.of} ${n.network} ${n.since}`} data-testid="many-new">
              <th scope="row">{networkName(n)}</th>
              <td>{ago(n.since, now)}</td>
              <td>{ago(n.last, now)}</td>
              <td className="n">{n.came.toLocaleString("en-US")}</td>
              <td className="n">{n.turned_away.toLocaleString("en-US")}</td>
              <td className="n">
                {!n.network || !stopped ? (
                  <span className="soft">–</span>
                ) : stopped.includes(n.network) ? (
                  "stopped"
                ) : (
                  <Button small look="line" onClick={() => onStop(n.network!)} aria-label={`Stop new free numbers from ${n.network}`}>
                    Stop them
                  </Button>
                )}
              </td>
            </tr>
          ))}
        </Table>
      ) : (
        <p className="soft none">No network has brought so many.</p>
      )}
      {more}
      {others ? <p className="soft">There are more. These have the most.</p> : null}
    </>
  );
}

/** The first rows, and all of them after a press. */
function useSome<T>(rows: T[], first = FIRST) {
  const [whole, setWhole] = React.useState(false);
  const more =
    rows.length > first && !whole ? (
      <p style={{ marginTop: 12 }}>
        <Button small look="line" onClick={() => setWhole(true)}>
          Show all {rows.length}
        </Button>
      </p>
    ) : null;
  return { rows: whole ? rows : rows.slice(0, first), more };
}

function Computers({ all, now }: { all: Computer[] | null; now: number }) {
  const [part, setPart] = React.useState("");
  const text = part.trim().toLowerCase();
  const fits = (all ?? []).filter((c) => [c.name, c.id, c.place, c.owner, ...does(c)].some((f) => f?.toLowerCase().includes(text)));
  const { rows, more } = useSome(fits);
  return (
    <Section title="Computers" more={all ? <span className="soft">{count(all.length, "computer")}</span> : null}>
      {all === null ? <p className="soft none">It is being looked at.</p> : null}
      {all?.length === 0 ? <p className="soft none">No computer is here yet.</p> : null}
      {(all ?? [])
        .filter((c) => c.program?.like_stopped)
        .map((c) => (
          <p key={c.id} data-testid="like-stopped">
            <Link href={pageOfComputer(c.id) as Route}>{c.name}</Link> may be a computer that we have stopped. Its page says why.
          </p>
        ))}
      {all && all.length > 5 ? (
        <div style={{ margin: "16px 0", maxWidth: 420 }}>
          <Input label="A part of the name, place, number or work" type="search" autoComplete="off" value={part} onChange={(e) => setPart(e.target.value)} />
        </div>
      ) : null}
      {rows.length ? (
        <Table label="Computers" heads={["Computer", "Where", "Is there", "Does", "Connected now", "VPN this month", "Orders in 30 days"]} ends={3}>
          {rows.map((c) => (
            <tr key={c.id} data-testid="computer">
              <th scope="row">
                <span className="withos">
                  <Machine platform={c.platform} name={c.name} model={c.model} />
                  <Link href={pageOfComputer(c.id) as Route}>{c.name}</Link>
                </span>
              </th>
              <td>{c.place || <span className="soft">not known</span>}</td>
              <td>{c.there ? "Yes" : <span className="soft">No, seen {ago(c.seen, now)}</span>}</td>
              <td>{does(c).join(", ") || <span className="soft">nothing now</span>}</td>
              <td className="n">{c.vpn ? (c.vpn.active ?? c.vpn.open) : <span className="soft">–</span>}</td>
              <td className="n">{c.vpn ? bytes(both(c.vpn.month_bytes_in, c.vpn.month_bytes_out)) : <span className="soft">–</span>}</td>
              <td className="n">{c.offer?.orders_month ?? 0}</td>
            </tr>
          ))}
        </Table>
      ) : text ? (
        <p className="soft none">Nothing fits.</p>
      ) : null}
      {more}
    </Section>
  );
}

export interface ListProps<T> {
  all: T[];
  names: Map<string, string>;
  accounts?: Account[];
  now: number;
  none: string;
  /** The page is about one of them, so its column is left out. */
  without?: "customer" | "computer";
}

/** The customer, by the address when the number has an account. */
export function Who({ id, accounts }: { id: string; accounts?: Account[] }) {
  return <Link href={pageOfCustomer(id) as Route}>{whose(accounts, id)?.mail ?? `Customer ${id.slice(0, 8)}`}</Link>;
}
const Where = ({ id, names }: { id: string; names: Map<string, string> }) => <Link href={pageOfComputer(id) as Route}>{names.get(id) ?? `Computer ${id.slice(0, 8)}`}</Link>;

const left = <T,>(without: ListProps<T>["without"], customer: string, computer: string) =>
  [without === "customer" ? null : customer, without === "computer" ? null : computer].filter((h): h is string => !!h);

export function Connections({ all, names, accounts, now, none, without }: ListProps<Connection>) {
  const { rows, more } = useSome(all);
  if (!all.length) return <p className="soft none">{none}</p>;
  return (
    <>
      <Table label="Connections" heads={[...left(without, "Customer", "Computer"), "Place", "Began", "State", "Sent and received"]} ends={1}>
        {rows.map((c) => (
          <tr key={c.id} data-testid="connection">
            {without === "customer" ? null : <td>{c.customer ? <Who id={c.customer} accounts={accounts} /> : "Forgotten"}</td>}
            {without === "computer" ? null : <td><Where id={c.machine} names={names} /></td>}
            <td>{placeName(c.region)}</td>
            <td>{ago(c.began, now)}</td>
            <td>{state(c, now)}</td>
            <td className="n">{bytes(both(c.bytes_in, c.bytes_out))}</td>
          </tr>
        ))}
      </Table>
      {more}
    </>
  );
}

/** Why a connection ended, in words. What is not in here is shown as it is written. */
const WHY: Record<string, string> = {
  replaced_by_same_device: "the phone made a new one",
  inner_ip_reclaimed: "its address was needed",
  provider_key_rotated: "the computer has a new key",
  stale_heartbeat: "nothing was heard of it",
};

function state(c: Connection, now: number) {
  if (!c.open) return `Ended${c.ended ? ` ${ago(c.ended, now)}` : ""}${c.why ? `: ${WHY[c.why] ?? c.why.replace(/_/g, " ")}` : ""}`;
  return c.last_seen ? `Open, heard ${ago(c.last_seen, now)}` : "Open";
}

export function Orders({ all, names, accounts, now, none, without }: ListProps<WorkOrder>) {
  const { rows, more } = useSome(all);
  if (!all.length) return <p className="soft none">{none}</p>;
  return (
    <>
      <Table label="Orders" heads={["Order", ...left(without, "Customer", "Computer"), "Ordered", "State", "Ran for"]} ends={1}>
        {rows.map((o) => (
          <tr key={o.id} data-testid="order">
            <td>{kindName(o.kind)} {o.id.slice(0, 8)}</td>
            {without === "customer" ? null : <td><Who id={o.customer} accounts={accounts} /></td>}
            {without === "computer" ? null : <td>{o.machine ? <Where id={o.machine} names={names} /> : <span className="soft">none yet</span>}</td>}
            <td>{ago(o.ordered, now)}</td>
            <td>{o.status.replace(/_/g, " ")}{o.computers > 1 ? `, on ${o.computers} computers one after another` : ""}</td>
            <td className="n">{ran(o, now)}</td>
          </tr>
        ))}
      </Table>
      {more}
    </>
  );
}

export function ran({ began, ended }: { began?: string; ended?: string }, now: number) {
  if (!began) return <span className="soft">–</span>;
  const s = Math.max(0, Math.round(((ended ? Date.parse(ended) : now) - Date.parse(began)) / 1000));
  return duration(s);
}
export const duration = (s: number) => (s < 60 ? `${s} s` : s < 3_600 ? `${Math.floor(s / 60)} min` : `${Math.floor(s / 3_600)} h ${Math.floor((s % 3_600) / 60)} min`);

type Row = { id: string; name: string; since?: string; last?: string; leaving?: boolean; vpn?: VpnCustomer };

/** Everybody with an account, and whoever uses the VPN by a number alone: the newest on top. */
export function rowsOf(network: Net, accounts: Account[]): Row[] {
  const seen = new Set<string>();
  const with_ = accounts.map((a): Row => {
    const vpn = network.customers.find((c) => c.id === a.user || a.workspaces?.includes(c.id));
    if (vpn) seen.add(vpn.id);
    return { id: a.workspaces?.[0] ?? a.user, name: a.mail, since: a.since, last: a.last, leaving: a.leaving, vpn };
  });
  const without = network.customers.filter((c) => !seen.has(c.id)).map((c): Row => ({ id: c.id, name: `Customer ${c.id.slice(0, 8)}`, last: c.last, vpn: c }));
  const at = (r: Row) => Date.parse(r.vpn?.last ?? r.last ?? r.since ?? "") || 0;
  return [...with_, ...without].sort((a, b) => at(b) - at(a));
}

function Customers({ network, accounts, now }: { network: Net; accounts: Account[]; now: number }) {
  const [part, setPart] = React.useState("");
  const text = part.trim().toLowerCase();
  const all = rowsOf(network, accounts);
  const { rows, more } = useSome(all.filter((r) => [r.name, r.id].some((f) => f.toLowerCase().includes(text))));
  if (!all.length) return <p className="soft none">Nobody has an account yet.</p>;
  return (
    <>
      {all.length > 5 ? (
        <div style={{ margin: "16px 0", maxWidth: 420 }}>
          <Input label="A part of the address or number" type="search" autoComplete="off" value={part} onChange={(e) => setPart(e.target.value)} />
        </div>
      ) : null}
      {rows.length ? (
        <Table label="Customers" heads={["Customer", "Here since", "Signed in", "VPN from", "Connected now", "VPN this month"]} ends={2}>
          {rows.map((r) => (
            <tr key={r.id} data-testid="customer">
              <th scope="row">
                <Link href={pageOfCustomer(r.id) as Route}>{r.name}</Link>
                {r.leaving ? <span className="soft"> closes the account</span> : null}
              </th>
              <td>{r.since ? ago(r.since, now) : <span className="soft">has no account</span>}</td>
              <td>{r.last ? ago(r.last, now) : <span className="soft">–</span>}</td>
              <td>{r.vpn?.regions?.map(placeName).join("; ") || <span className="soft">–</span>}</td>
              <td className="n">{r.vpn?.open ?? 0}</td>
              <td className="n">{r.vpn ? bytes(both(r.vpn.month_bytes_in, r.vpn.month_bytes_out)) : <span className="soft">–</span>}</td>
            </tr>
          ))}
        </Table>
      ) : (
        <p className="soft none">Nothing fits.</p>
      )}
      {more}
    </>
  );
}
