"use client";

import * as React from "react";
import Link from "next/link";
import type { Route } from "next";

import { Button, Head, Trouble } from "@/design";
import { formatGrid } from "@/lib/grid";
import { read } from "@/lib/look";
import { when } from "@/lib/words";

import { pageOf } from "../people/find";
import { type Act, pageOfComputer, pageOfCustomer, useActs } from "./data";
import { pageOfMisuse } from "./misuse";
import { Table } from "./table";

const ID = "[0-9a-f-]{36}";
/** What an act was, by its call. The first that fits. */
const ACTS: [call: RegExp, words: string][] = [
  [/^GET \/acts/, "Read this log"],
  [/^GET \/people\/accounts/, "Looked at the customers"],
  [/^POST \/people\/find/, "Searched for a person"],
  [/^GET \/requests/, "Looked at the requests about personal data"],
  [/^GET \/people\/.*\/requests$/, "Looked at what a person asked about their data"],
  [/^POST \/people\/.*\/requests$/, "Wrote down a request about personal data"],
  [/^POST \/people\/.*\/file$/, "Made the file with the data of a person"],
  [/^POST \/people\/.*\/erase$/, "Set the account of a person to be deleted"],
  [/^POST \/people\/.*\/keep$/, "Took back that an account is to be deleted"],
  [/^POST \/people\/.*\/end$/, "Ended a request about personal data"],
  [/^GET \/misuse\/.*\/exit$/, "Looked up who had the exit of a report of misuse"],
  [/^GET \/misuse\/./, "Looked at a report of misuse"],
  [/^GET \/misuse/, "Looked at the reports of misuse"],
  [/^POST \/misuse$/, "Wrote down a report of misuse"],
  [/^POST \/misuse\/.*\/computers\/.*stop$/, "Stopped a computer because of a report"],
  [/^POST \/misuse\/.*\/customers\/.*stop$/, "Stopped a balance because of a report"],
  [/^POST \/misuse\/.*\/vpn\/.*stop$/, "Stopped the VPN of a customer because of a report"],
  [/^GET \/vpn\/customers/, "Looked whether the VPN of a customer is stopped"],
  [/^PUT \/vpn\/customers/, "Stopped the VPN of a customer, or let it go on"],
  [/^POST \/misuse\/.*\/end$/, "Ended a report of misuse"],
  [/^POST \/misuse\/.*\/forget$/, "Forgot who told us of a misuse"],
  [/^GET \/wishes/, "Looked at who asked to come in"],
  [/^GET \/network\/connections/, "Looked at VPN connections"],
  [/^GET \/network\/used-up/, "Looked at the networks that bring many new numbers"],
  [/^PUT \/network\/stops/, "Stopped new free numbers from a network, or let them come again"],
  [/^GET \/network/, "Looked at the network"],
  [/^POST \/providers\/list/, "Looked at the list of computers"],
  [/^GET \/programs/, "Looked at the versions of the computers"],
  [/^GET \/work\/offers/, "Looked at what the computers do"],
  [/^GET \/abuse-queue/, "Looked at reports of abuse"],
  [/^GET \/earnings/, "Looked at what somebody earned"],
  [/^GET \/work\/orders/, "Looked at orders"],
  [/^GET \/credit\/accounts/, "Looked at a balance"],
  [/^GET \/credit\/(money|receipts)/, "Looked at money that waits"],
  [/^GET \/credit/, "Looked at the balances"],
  [/^POST \/credit\/grants/, "Gave GRID"],
  [/^POST \/credit\/takebacks/, "Took GRID back"],
  [/^POST \/credit\/accounts\/.*freeze/, "Stopped a balance, or let it go on"],
  [/^POST \/credit\/holds/, "Gave held GRID back"],
  [/^POST \/credit\/money/, "Settled money that waited"],
  [/^POST \/alarms/, "Closed an alarm"],
  [/build-trust$/, "Said whether a computer may work"],
  [/^POST \/providers\/.*removal$/, "Took a computer out"],
  [/^PUT \/providers\/.*stop$/, "Stopped a computer, or let it work again"],
  [/^GET \/providers/, "Looked at a computer"],
  [/^POST \/programs/, "Ordered a version of the program"],
  [/^POST \/earnings/, "Stopped payouts, or let them go on"],
  [/^POST \/wishes\/invite/, "Invited somebody"],
  [/^POST \/wishes\/forget/, "Deleted a wish to come in"],
];
export const actWords = (act: string) => ACTS.find(([is]) => is.test(act))?.[1] ?? act;

/** The computer or the customer that it was about, when the call names one. */
export function whom({ act, said }: Pick<Act, "act" | "said">): { name: string; page: string } | null {
  const customer = act.match(new RegExp(`customer=(${ID})`))?.[1] ?? act.match(new RegExp(`/(?:credit/accounts|vpn/customers|misuse/${ID}/(?:customers|vpn))/(${ID})`))?.[1] ?? (typeof said?.workspace_id === "string" ? said.workspace_id : undefined);
  const machine = act.match(new RegExp(`machine=(${ID})`))?.[1] ?? act.match(new RegExp(`/(?:providers|misuse/${ID}/computers)/(${ID})`))?.[1];
  if (customer) return { name: `Customer ${customer.slice(0, 8)}`, page: pageOfCustomer(customer) };
  const person = act.match(new RegExp(`/people/(${ID})`))?.[1];
  if (person) return { name: `Person ${person.slice(0, 8)}`, page: pageOf({ user: person }) };
  if (machine) return { name: `Computer ${machine.slice(0, 8)}`, page: pageOfComputer(machine) };
  const report = act.match(new RegExp(`/misuse/(${ID})`))?.[1];
  if (report) return { name: `Report ${report.slice(0, 8)}`, page: pageOfMisuse(report) };
  return null;
}

function About(a: Act) {
  const it = whom(a);
  return it ? <Link href={it.page as Route}>{it.name}</Link> : <span className="soft">–</span>;
}

const word = (name: string, value: unknown) =>
  value === "(not kept)" ? "not kept here"
    : (name === "amount" || name === "available") && /^-?\d+$/.test(String(value)) ? formatGrid(String(value))
      : name === "for" || name === "why" ? String(value).replace(/_/g, " ")
      : typeof value === "boolean" ? (value ? "yes" : "no")
        : typeof value === "object" ? JSON.stringify(value) : String(value);

const details = (said?: Record<string, unknown>) =>
  Object.entries(said ?? {})
    .filter(([name]) => name !== "workspace_id")
    .map(([name, value]) => `${name.replace(/_/g, " ")}: ${word(name, value)}`)
    .join(", ");

const STANDS: Record<string, string> = {
  ended_how: "the report is", open: "open requests", files: "files made", state: "the request is",
  held: "stopped", trusted: "may work with private apps", removed: "taken out", available: "balance", frozen: "stopped", stopped: "payouts stopped",
};

/** How it stood and how it stands: "stopped: no, then yes". Of what was refused only how it stood. */
export const change = ({ act, before, after }: Pick<Act, "act" | "before" | "after">) =>
  [...new Set([...Object.keys(before ?? {}), ...Object.keys(after ?? {})])]
    .map((name) => {
      const [was, is] = [before, after].map((all) => (all && name in all ? word(name, all[name]) : undefined));
      // Two things have a field of this name: the payouts of a computer and the VPN of a customer.
      return `${act.includes("/vpn/") && name === "stopped" ? "stopped" : STANDS[name] ?? name.replace(/_/g, " ")}: ${was === undefined ? `now ${is}` : is === undefined ? was : `${was}, then ${is}`}`;
    })
    .join("; ");

const how = ({ status }: Act) => (status === undefined ? "Not known" : status < 400 ? "Done" : `Refused (${status})`);

/** What the people who look after ioGrid did and looked at. Nobody can change or delete a line of it, us included. */
export function Log() {
  const first = useActs();
  const [older, setOlder] = React.useState<Act[]>([]);
  const [more, setMore] = React.useState<boolean | null>(null);
  const [error, setError] = React.useState<string | null>(null);
  const [asks, setAsks] = React.useState(false);
  const all = [...(first.data?.acts ?? []), ...older];

  async function before() {
    setAsks(true);
    try {
      const got = await read<{ acts: Act[]; more: boolean }>(`/api/v1/admin/acts?before=${all.at(-1)!.id}`);
      setOlder((so) => [...so, ...got.acts]);
      setMore(got.more);
      setError(null);
    } catch (e) {
      setError((e as Error).message);
    }
    setAsks(false);
  }

  return (
    <>
      <Head title="What administrators did" lead="Each act, and each look at people or computers, the same look once an hour. The database refuses to change a line, and to delete one before it is a year old." back={{ href: "/network", word: "Network" }} />
      <div className="sec end">
        {first.error ?? error ? <Trouble>The log could not be loaded: {first.error ?? error}</Trouble> : null}
        {!first.data && !first.error ? <p className="soft none">It is being looked at.</p> : null}
        {first.data && !all.length ? <p className="soft none">Nothing stands here yet.</p> : null}
        {all.length ? (
          <Table label="What administrators did" heads={["When", "Who", "What", "About", "With", "Before, then after", "How it ended"]}>
            {all.map((a) => (
              <tr key={a.id} data-testid="act">
                <td className="nw">{when(a.at)}</td>
                <td>{a.who ?? `a person, ${a.by.slice(0, 8)}`}</td>
                <td>{actWords(a.act)}</td>
                <td><About {...a} /></td>
                <td>{details(a.said) || <span className="soft">–</span>}</td>
                <td>{change(a) || <span className="soft">–</span>}</td>
                <td style={a.status !== undefined && a.status >= 400 ? { color: "var(--bad)" } : undefined}>{how(a)}</td>
              </tr>
            ))}
          </Table>
        ) : null}
        {(more ?? first.data?.more) ? (
          <p style={{ marginTop: 16 }}>
            <Button look="line" disabled={asks} onClick={() => void before()}>
              Show older ones
            </Button>
          </p>
        ) : null}
      </div>
    </>
  );
}
