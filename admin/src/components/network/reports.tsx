"use client";

import * as React from "react";

import { Button, Head, Input, Trouble } from "@/design";
import { browserApi } from "@/lib/api";
import { type Cell, csv, save } from "@/lib/csv";
import { answer, read } from "@/lib/look";
import { count } from "@/lib/words";

import { idOf, type Mac, MOST_MACS, nameOf } from "../macs/macs";
import { type Account, type Act, both, type Connection, kindName, placeName, type WorkOrder } from "./data";
import { actWords, change, whom } from "./log";
import { MISUSE, type Misuse } from "./misuse";

const DAY = 86_400_000;

/** From the begin of a day until the end of a day, in UTC. The end itself does not belong to it. */
type Time = { since: number; end: number };

/** What a list of a service answers: some rows, the newest first, and whether there are more before them. */
type Page<K extends string, T> = { [key in K]: T[] } & { more: boolean };

/**
 * All rows of that time, page after page, from the newest back. A list that is asked by time begins at the end of it;
 * one that is asked by the number of a line (before) has to be read from the newest line on.
 */
async function all<K extends string, T>(path: string, name: K, at: (row: T) => string, { since, end }: Time, before?: (row: T) => number): Promise<T[]> {
  const rows: T[] = [];
  for (let from = !before && end < Date.now() ? new Date(end).toISOString() : ""; ; ) {
    const page: Page<K, T> = await read(`${path}${from && `?before=${encodeURIComponent(from)}`}`);
    const got = page[name];
    rows.push(...got.filter((row) => Date.parse(at(row)) >= since && Date.parse(at(row)) < end));
    const last = got.at(-1);
    if (!page.more || !last || Date.parse(at(last)) < since) return rows;
    from = before ? String(before(last)) : at(last);
  }
}

const connections = (t: Time) => all<"connections", Connection>("/api/v1/admin/network/connections", "connections", (c) => c.began, t);
const orders = (t: Time) => all<"orders", WorkOrder>("/api/v1/admin/work/orders", "orders", (o) => o.ordered, t);

const short = (id?: string) => id?.slice(0, 8);
const FAILED = ["failed", "timed_out", "rejected"];
const plus = (a?: number, b?: number) => both(a, b) ?? undefined;

type Use = { day: string; what: string; customer?: string; times: number; failed?: number; in?: number; out?: number; seconds?: number };

/** What each customer used on each day, the newest day first. What nobody has measured stays empty and is no 0. */
async function usage(t: Time): Promise<Use[]> {
  const [vpn, work] = await Promise.all([connections(t), orders(t)]);
  const sums = new Map<string, Use>();
  const add = (use: Use) => {
    const key = [use.day, use.what, use.customer].join();
    const so = sums.get(key);
    sums.set(key, so ? { ...so, times: so.times + 1, failed: plus(so.failed, use.failed), in: plus(so.in, use.in), out: plus(so.out, use.out), seconds: plus(so.seconds, use.seconds) } : use);
  };
  for (const c of vpn) add({ day: c.began.slice(0, 10), what: "VPN", customer: c.customer, times: 1, in: c.bytes_in, out: c.bytes_out });
  for (const o of work) {
    const seconds = o.began && o.ended ? Math.max(0, Date.parse(o.ended) - Date.parse(o.began)) / 1000 : undefined;
    add({ day: o.ordered.slice(0, 10), what: kindName(o.kind), customer: o.customer, times: 1, failed: FAILED.includes(o.status) ? 1 : 0, seconds });
  }
  return [...sums.values()].sort((a, b) => b.day.localeCompare(a.day) || a.what.localeCompare(b.what) || (a.customer ?? "").localeCompare(b.customer ?? ""));
}

const values = (said?: Record<string, unknown>) => (Object.keys(said ?? {}).length ? JSON.stringify(said) : "");

const DID: Record<string, string> = { computer: "stopped a computer", customer: "stopped a balance" };
const ENDED = { answered: "answered", nothing: "nothing had to be done" };

type Report = { name: string; about: string; file: string; heads: string[]; rows: (time: Time) => Promise<Cell[][]> };

const REPORTS: Report[] = [
  {
    name: "Connections of the VPN",
    about: "Which customer, over which computer, from when to when, how much, and why it ended. Never what somebody visited: nobody keeps that.",
    file: "vpn-connections",
    heads: ["Connection", "Customer", "Computer", "Place", "Began", "Ended", "Why it ended", "Bytes in", "Bytes out"],
    rows: async (time) =>
      (await connections(time)).map((c) => [c.id, short(c.customer), short(c.machine), placeName(c.region), c.began, c.ended, c.why, c.bytes_in, c.bytes_out]),
  },
  {
    name: "Usage",
    about: "What each customer used on each day: connections of the VPN and how much went through, and builds, phones and programs with their minutes. Everything counts on the day on which it began. What nobody measured stays empty.",
    file: "usage",
    heads: ["Day", "What", "Customer", "How many", "Failed", "Bytes in", "Bytes out", "Minutes on a computer"],
    rows: async (time) =>
      (await usage(time)).map((u) => [u.day, u.what, short(u.customer), u.times, u.failed, u.in, u.out, u.seconds === undefined ? undefined : Math.round(u.seconds / 6) / 10]),
  },
  {
    name: "Orders",
    about: "Builds, phones and programs: who ordered them, which computer had them, how long they ran and how they ended.",
    file: "orders",
    heads: ["Order", "What", "Customer", "Computer", "State", "Ordered", "Began", "Ended", "Computers that had it"],
    rows: async (time) => (await orders(time)).map((o) => [o.id, kindName(o.kind), short(o.customer), short(o.machine), o.status, o.ordered, o.began, o.ended, o.computers]),
  },
  {
    name: "Reports of misuse",
    about: "What people told us about a misuse in that time: when it came, when it happened, what we did and how it ended. Without who told us, their words and the exit.",
    file: "misuse",
    heads: ["Report", "Came", "Written down", "Happened", "Names an order", "What was done", "Ended", "How"],
    rows: async (time) =>
      (await all<"reports", Misuse>(MISUSE, "reports", (r) => r.noted_at, time)).map((r) => [
        r.id, r.arrived_on, r.noted_at, r.happened_at, r.order ? "yes" : "", r.did.filter((d) => d in DID).map((d) => DID[d]).join(", "), r.ended_at, r.ended_how && ENDED[r.ended_how],
      ]),
  },
  {
    name: "What administrators did",
    about: "Each act and each look at people or computers: who, when, what, on whom, and how it stood before and after. The database refuses to change a line, and to delete one before it is a year old.",
    file: "administrators",
    heads: ["Line", "When", "Who", "What", "On whom", "With", "Before and after", "The call", "Answer"],
    rows: async (time) =>
      (await all<"acts", Act>("/api/v1/admin/acts", "acts", (a) => a.at, time, (a) => a.id)).map((a) => [
        a.id, a.at, a.who ?? short(a.by), actWords(a.act), whom(a)?.name, values(a.said), change(a), a.act, a.status,
      ]),
  },
  {
    name: "Accounts",
    about: "Who opened an account in that time and still has it, with the address. It is personal data: keep the file only as long as you need it.",
    file: "accounts",
    heads: ["Number", "Address", "Opened", "Last signed in", "Closes"],
    rows: async (time) =>
      (await all<"accounts", Account>("/api/v1/admin/people/accounts", "accounts", (a) => a.since, time)).map((a) => [short(a.user), a.mail, a.since, a.last, a.leaving ? "yes" : ""]),
  },
  {
    name: "Computers",
    about: "Every computer that was ever added, also those that were taken out, whatever the days above.",
    file: "computers",
    heads: ["Number", "Name", "Owner", "System", "Version", "Last heard of", "Taken out"],
    rows: async () => {
      const macs: Mac[] = [];
      for (let pageToken: string | undefined = ""; pageToken !== undefined; ) {
        const got: { providers?: Mac[]; page?: { nextPageToken?: string } } = answer(await browserApi().post("/api/v1/admin/providers/list", { page: { pageSize: MOST_MACS, pageToken } }));
        macs.push(...(got.providers ?? []));
        pageToken = got.page?.nextPageToken || undefined;
      }
      return macs.map((m) => [idOf(m), nameOf(m), short(m.ownerUserId?.value), m.hostInfo?.platform, m.hostInfo?.daemonVersion, m.lastSeenAt, m.removedAt]);
    },
  },
];

const day = (at: number) => new Date(at).toISOString().slice(0, 10);
const beginOf = (date: string) => Date.parse(`${date}T00:00:00Z`);

/** Tables for whoever has to look at ioGrid from outside: an auditor, an authority, the books. */
export function Reports() {
  const [since, setSince] = React.useState(() => day(Date.now() - 30 * DAY));
  const [until, setUntil] = React.useState(() => day(Date.now()));
  const [busy, setBusy] = React.useState<string | null>(null);
  const [said, setSaid] = React.useState<{ name: string; words: string; bad?: boolean } | null>(null);
  const time = { since: beginOf(since), end: beginOf(until) + DAY };
  const right = time.since < time.end;

  async function download(r: Report) {
    if (busy) return;
    setBusy(r.name);
    setSaid(null);
    try {
      const rows = await r.rows(time);
      save(`iogrid-${r.file}-${since}-to-${until}.csv`, csv([r.heads, ...rows]));
      setSaid({ name: r.name, words: `${count(rows.length, "line")} in the file.` });
    } catch (e) {
      setSaid({ name: r.name, words: `There is no file: ${(e as Error).message}`, bad: true });
    } finally {
      setBusy(null);
    }
  }

  return (
    <>
      <Head title="Reports" lead="Tables for an auditor or an authority, of what began in the days that you choose. All times are UTC. Each download stands in the log of what administrators did." back={{ href: "/network", word: "Network" }} />
      <div className="sec end">
        <div style={{ display: "flex", flexWrap: "wrap", gap: 16 }}>
          <div style={{ flex: "0 1 220px" }}>
            <Input label="Since" type="date" value={since} max={until || day(Date.now())} onChange={(e) => setSince(e.target.value)} />
          </div>
          <div style={{ flex: "0 1 220px" }}>
            <Input label="Until, this day too" type="date" value={until} min={since} max={day(Date.now())} onChange={(e) => setUntil(e.target.value)} />
          </div>
        </div>
        {right ? null : <Trouble>Choose two days, the first one not after the last one.</Trouble>}
        <ul className="list" aria-label="Reports">
          {REPORTS.map((r) => (
            <li key={r.name} data-testid="report" style={{ flexWrap: "wrap" }}>
              <div style={{ flex: "1 1 260px", maxWidth: 760 }}>
                <b>{r.name}</b>
                <p className="soft">{r.about}</p>
                {said?.name === r.name && !said.bad ? <p role="status">{said.words}</p> : null}
                {said?.name === r.name && said.bad ? <Trouble>{said.words}</Trouble> : null}
              </div>
              <Button look="line" about={r.name} busy={busy === r.name} disabled={!right} onClick={() => void download(r)}>
                Download
              </Button>
            </li>
          ))}
        </ul>
        <p className="soft" style={{ marginTop: 24 }}>
          What we keep, why and for how long stands on <a href="https://iogrid.org/privacy">iogrid.org/privacy</a>. Customers and computers stand here with the first eight signs of their number, as on the other pages. The VPN names a customer
          by the account, everything else by the workspace.
        </p>
      </div>
    </>
  );
}
