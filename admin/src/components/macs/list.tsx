"use client";

import * as React from "react";
import Link from "next/link";
import type { Route } from "next";

import { ButtonLink, Input, Machine, Section, Trouble } from "@/design";
import { formatGrid } from "@/lib/grid";
import { hostInfoLines } from "@/lib/host-info";
import { read, useNow } from "@/lib/look";
import { ago, count, sentence } from "@/lib/words";

import { pageOfMac } from "../people/find";
import { type About, Nothing, Steady, useStanding } from "../standing";
import { idOf, type Mac, type MacList, MOST_MACS, nameOf, useMacs, waits } from "./macs";
import { NEW_MACS, NewMacs } from "./new-macs";

/** Whether it may work, in two words, and "removed" before everything. */
export function stateOf(mac: Mac): { says: string; bad?: boolean } {
  const c = mac.buildCheck;
  if (mac.removedAt) return { says: "Taken out" };
  if (c?.checked) return { says: "May work" };
  if (waits(mac)) return { says: "Waits for a yes", bad: true };
  if (c?.answeredAt) return { says: `Not yet: ${c.reason ?? ""}` };
  return { says: "May not work with private apps" };
}

/** "PROVIDER_STATUS_ACTIVE" → "active" */
export const statusOf = (mac: Mac) => (mac.status ?? "").replace("PROVIDER_STATUS_", "").toLowerCase();

/** One line about a machine: what it is, and whether it may work. */
export const macLine = (mac: Mac) => [hostInfoLines(mac.hostInfo)[1], stateOf(mac).says].filter(Boolean).map((s) => sentence(s!)).join(" ");

/** Money of the settlement comes in millionths; null when it could not be read. */
export type Earned = { grid: string; builds: number };
type Money = { micros?: string };

export async function readEarned(id: string): Promise<Earned> {
  const { summary } = await read<{ summary?: { settledGrid?: Money; settledBuilds?: string } }>(`/api/v1/admin/providers/${encodeURIComponent(id)}/earnings`);
  return { grid: formatGrid(`${summary?.settledGrid?.micros ?? 0}000`.replace(/^0+(?=\d)/, "")), builds: Number(summary?.settledBuilds ?? 0) };
}

/** What each machine brought, one question for each, as soon as its name is there. One that fails takes away no other. */
function useEarned(ids: string[]): Record<string, Earned | null> {
  const [all, setAll] = React.useState<Record<string, Earned | null>>({});
  const asked = React.useRef(new Set<string>());
  const key = ids.join(" ");
  React.useEffect(() => {
    for (const id of key.split(" ").filter(Boolean)) {
      if (asked.current.has(id)) continue;
      asked.current.add(id);
      readEarned(id).then(
        (earned) => setAll((before) => ({ ...before, [id]: earned })),
        () => setAll((before) => ({ ...before, [id]: null })),
      );
    }
  }, [key]);
  return all;
}

export const earnedWords = (earned: Earned | null | undefined) =>
  earned === undefined ? "being looked at" : earned === null ? "could not be loaded" : earned.builds || earned.grid !== "0 GRID" ? `${earned.grid} for ${count(earned.builds, "build")}` : "nothing yet";

const ALL: About<MacList, Mac> = { rows: ({ macs }) => macs, key: idOf, gone: () => "It does not stand in the list any more." };

/** Every machine that was ever added, who waits for a yes on top. */
export const Macs = () => (
  <Steady>
    <Everything />
  </Steady>
);

function Everything() {
  const look = useMacs();
  const wait = useStanding(look, NEW_MACS);
  const all = useStanding(look, ALL);
  const now = useNow();
  const [part, setPart] = React.useState("");
  const macs = look.data?.macs ?? [];
  const text = part.trim().toLowerCase();
  const shown = all.places?.map((p) => p.row).filter((m) => [m.displayName, idOf(m), m.ownerUserId?.value].some((f) => f?.toLowerCase().includes(text))) ?? [];
  const earned = useEarned(macs.map(idOf));
  return (
    <>
      <Section title="Wait for a yes">
        <Nothing in={[wait]}>Nobody waits for a yes.</Nothing>
        <NewMacs list={wait} now={now} />
      </Section>
      <Section title="All of them" more={look.data ? <span className="soft">{count(macs.length, "machine")}{look.data.more ? " or more" : ""}</span> : null}>
        {look.data && macs.length === 0 ? <p className="soft none">No machine is here yet.</p> : null}
        {macs.length > 5 ? (
          <div style={{ marginTop: 16, maxWidth: 420 }}>
            <Input label="A part of the name or number" type="search" autoComplete="off" value={part} onChange={(e) => setPart(e.target.value)} />
          </div>
        ) : null}
        <ul className="list" aria-label="All of them">
          {shown.map((mac) => {
            const id = idOf(mac);
            const { says, bad } = stateOf(mac);
            const [system, hardware] = hostInfoLines(mac.hostInfo);
            return (
              <li key={id} className="stk" data-testid="mac">
                <Machine platform={mac.hostInfo?.platform} name={nameOf(mac)} model={mac.hostInfo?.model} />
                <div className="w">
                  <b>
                    <Link href={pageOfMac(id) as Route}>{nameOf(mac)}</Link>
                  </b>
                  <span>{[system, hardware].filter(Boolean).join(". ") || "It has not said what it is."}</span>
                  <span>
                    <b style={{ color: bad ? "var(--bad)" : "var(--ink)", fontWeight: 600 }}>{sentence(says)}</b> Heard {ago(mac.lastSeenAt, now)}. Settled on the chain: {earnedWords(earned[id])}.
                  </span>
                </div>
                <ButtonLink small look="line" href={pageOfMac(id)} about={nameOf(mac)}>
                  Open
                </ButtonLink>
              </li>
            );
          })}
        </ul>
        {text && shown.length === 0 ? <p className="soft none">Nothing with this name or number{look.data?.more ? ` among the first ${MOST_MACS}` : ""}.</p> : null}
        {look.data === null && look.error ? <Trouble>There may be some, only nobody knows now.</Trouble> : null}
      </Section>
    </>
  );
}
