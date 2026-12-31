"use client";

import * as React from "react";

import { Button, Head, Input, Trouble } from "@/design";
import { browserApi } from "@/lib/api";
import { type Cell, csv, save } from "@/lib/csv";
import { answer, read } from "@/lib/look";
import { count } from "@/lib/words";

import { idOf, type Mac, MOST_MACS, nameOf } from "../macs/macs";
import { type Account, type Act, type Connection, kindName, placeName, type WorkOrder } from "./data";
import { actWords } from "./log";

/** What a list of a service answers: some rows, the newest first, and whether there are more before them. */
type Page<K extends string, T> = { [key in K]: T[] } & { more: boolean };

/** All rows since then, page after page, from the newest back. */
async function all<K extends string, T>(path: string, name: K, at: (row: T) => string, before: (row: T) => string | number, since: number): Promise<T[]> {
  const rows: T[] = [];
  for (let from = ""; ; ) {
    const page: Page<K, T> = await read(`${path}${from && `?before=${encodeURIComponent(from)}`}`);
    const got = page[name];
    rows.push(...got.filter((row) => Date.parse(at(row)) >= since));
    const last = got.at(-1);
    if (!page.more || !last || Date.parse(at(last)) < since) return rows;
    from = String(before(last));
  }
}

const short = (id?: string) => id?.slice(0, 8);

type Report = { name: string; about: string; file: string; heads: string[]; rows: (since: number) => Promise<Cell[][]> };

const REPORTS: Report[] = [
  {
    name: "Connections of the VPN",
    about: "Which customer, over which computer, from when to when, how much, and why it ended. Never what somebody visited: nobody keeps that.",
    file: "vpn-connections",
    heads: ["Connection", "Customer", "Computer", "Place", "Began", "Ended", "Why it ended", "Bytes in", "Bytes out"],
    rows: async (since) =>
      (await all<"connections", Connection>("/api/v1/admin/network/connections", "connections", (c) => c.began, (c) => c.began, since)).map((c) => [
        c.id, short(c.customer), short(c.machine), placeName(c.region), c.began, c.ended, c.why, c.bytes_in, c.bytes_out,
      ]),
  },
  {
    name: "Orders",
    about: "Builds, phones and programs: who ordered them, which computer had them, how long they ran and how they ended.",
    file: "orders",
    heads: ["Order", "What", "Customer", "Computer", "State", "Ordered", "Began", "Ended", "Computers that had it"],
    rows: async (since) =>
      (await all<"orders", WorkOrder>("/api/v1/admin/work/orders", "orders", (o) => o.ordered, (o) => o.ordered, since)).map((o) => [
        o.id, kindName(o.kind), short(o.customer), short(o.machine), o.status, o.ordered, o.began, o.ended, o.computers,
      ]),
  },
  {
    name: "What administrators did",
    about: "Each act and each look at people or computers. The database refuses to change or delete a line.",
    file: "administrators",
    heads: ["Line", "When", "Who", "What", "The call", "With", "Answer"],
    rows: async (since) =>
      (await all<"acts", Act>("/api/v1/admin/acts", "acts", (a) => a.at, (a) => a.id, since)).map((a) => [
        a.id, a.at, a.who ?? short(a.by), actWords(a.act), a.act, Object.keys(a.said ?? {}).length ? JSON.stringify(a.said) : "", a.status,
      ]),
  },
  {
    name: "Accounts",
    about: "Who has an account that was opened since then, with the address. It is personal data: keep the file only as long as you need it.",
    file: "accounts",
    heads: ["Number", "Address", "Opened", "Last signed in", "Closes"],
    rows: async (since) =>
      (await all<"accounts", Account>("/api/v1/admin/people/accounts", "accounts", (a) => a.since, (a) => a.since, since)).map((a) => [short(a.user), a.mail, a.since, a.last, a.leaving ? "yes" : ""]),
  },
  {
    name: "Computers",
    about: "Every computer that was ever added, also those that were taken out, whatever the day above.",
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

/** Tables for whoever has to look at ioGrid from outside: an auditor, an authority, the books. */
export function Reports() {
  const [since, setSince] = React.useState(() => day(Date.now() - 30 * 86_400_000));
  const [busy, setBusy] = React.useState<string | null>(null);
  const [said, setSaid] = React.useState<{ name: string; words: string; bad?: boolean } | null>(null);
  const from = Date.parse(`${since}T00:00:00Z`);

  async function download(r: Report) {
    if (busy) return;
    setBusy(r.name);
    setSaid(null);
    try {
      const rows = await r.rows(from);
      save(`iogrid-${r.file}-${since}-to-${day(Date.now())}.csv`, csv([r.heads, ...rows]));
      setSaid({ name: r.name, words: `${count(rows.length, "line")} in the file.` });
    } catch (e) {
      setSaid({ name: r.name, words: `There is no file: ${(e as Error).message}`, bad: true });
    } finally {
      setBusy(null);
    }
  }

  return (
    <>
      <Head title="Reports" lead="Tables for an auditor or an authority. All times are UTC. Each download stands in the log of what administrators did." back={{ href: "/network", word: "Network" }} />
      <div className="sec end">
        <div style={{ maxWidth: 260 }}>
          <Input label="Since" type="date" value={since} max={day(Date.now())} onChange={(e) => setSince(e.target.value)} />
        </div>
        <ul className="list" aria-label="Reports">
          {REPORTS.map((r) => (
            <li key={r.name} data-testid="report" style={{ flexWrap: "wrap" }}>
              <div style={{ flex: "1 1 260px", maxWidth: 760 }}>
                <b>{r.name}</b>
                <p className="soft">{r.about}</p>
                {said?.name === r.name && !said.bad ? <p role="status">{said.words}</p> : null}
                {said?.name === r.name && said.bad ? <Trouble>{said.words}</Trouble> : null}
              </div>
              <Button look="line" about={r.name} busy={busy === r.name} disabled={!Number.isFinite(from)} onClick={() => void download(r)}>
                Download
              </Button>
            </li>
          ))}
        </ul>
        <p className="soft" style={{ marginTop: 24 }}>
          What we keep, why and for how long stands on <a href="https://iogrid.org/privacy">iogrid.org/privacy</a>. Customers and computers stand here with the first eight signs of their number, as on the other pages.
        </p>
      </div>
    </>
  );
}
