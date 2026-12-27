"use client";

import * as React from "react";
import { useRouter } from "next/navigation";
import type { Route } from "next";

import { ButtonLink, Head, Section, Trouble } from "@/design";
import { useNow } from "@/lib/look";
import { ago, numberWord } from "@/lib/words";

import { people, useWishes } from "../asked/people";
import { ASKING, PersonRow } from "../asked/row";
import { useMacs, usePrograms, waiting } from "../macs/macs";
import { NEW_MACS, NewMacs } from "../macs/new-macs";
import { Alarms, ALARMS, useAlarms } from "../money/alarms";
import { useBalances } from "../money/balances";
import { Receipts, RECEIPTS, useReceipts } from "../money/receipts";
import { MONEY, useWaitingMoney, WaitingMoney } from "../money/waiting-money";
import { search } from "../people/find";
import { Find } from "../people/search";
import { Steady, useStanding } from "../standing";
import { Now, version, VersionNow } from "./now";

/** So many who ask stand here; all of them on their own page. */
const FIRST = 6;

/** What needs a person, by what each look has found. Null: that one has not worked yet. */
export function headline(found: (number | null)[], trouble: boolean): string {
  const need = found.reduce<number>((sum, n) => sum + (n ?? 0), 0);
  if (need > 0) return `${numberWord(need)} ${need === 1 ? "thing needs" : "things need"} you.`;
  if (trouble) return "Not everything could be looked at.";
  return found.includes(null) ? "Today" : "Nothing needs you.";
}

/**
 * Today: everything that waits for one of us, each with what solves it. It is put together here from the answers of
 * several services, so one that does not answer takes away its own part and no other, and the headline does not say
 * that nothing is there. Every part looks anew by itself (lib/look.ts), and nothing moves by that (standing.tsx).
 */
export const Today = () => (
  <Steady>
    <Parts />
  </Steady>
);

function Parts() {
  const now = useNow();
  const router = useRouter();
  const alarms = useAlarms();
  const { look: receipts, more } = useReceipts();
  const money = useWaitingMoney();
  const macs = useMacs();
  const wishes = useWishes();
  const balances = useBalances();
  const programs = usePrograms();
  const alarmed = useStanding(alarms, ALARMS);
  const paid = useStanding(receipts, RECEIPTS);
  const sent = useStanding(money, MONEY);
  const added = useStanding(macs, NEW_MACS);
  const ask = useStanding(wishes, ASKING);

  const everybody = wishes.data && people(wishes.data.wishes);
  const looks = [alarms, receipts, money, macs, wishes];
  const trouble = looks.some((look) => look.error);
  const title = headline(
    [
      alarms.data && alarms.data.alarms.length,
      receipts.data && receipts.data.all - receipts.data.receipts.filter((r) => !r.may_book && !r.may_close).length,
      money.data && Math.max(money.data.all, money.data.money.length),
      macs.data && waiting(macs.data.macs).length,
      ask.places && Math.min(1, ask.open),
    ],
    trouble,
  );
  const times = looks.map((look) => look.at);
  const at = times.includes(null) ? null : Math.min(...(times as number[]));
  const quiet = !trouble && [alarmed, paid, sent].every((list) => list.places?.length === 0);
  const newest = programs.data && version(programs.data).newest;

  return (
    <>
      <Head
        title={title}
        lead={
          <>
            {ask.open ? (
              <>
                <a href="#ask">
                  {numberWord(ask.open)} {ask.open === 1 ? "person asks" : "people ask"} to come in
                </a>
                .{" "}
              </>
            ) : null}
            {trouble ? "A part of it did not answer. It is tried again by itself." : at ? `Looked at ${ago(at, Math.max(now, at))}.` : "It is being looked at."}
          </>
        }
      >
        <Find
          onFind={(text) => {
            if (!text) return;
            search.carry(text);
            router.push("/people" as Route);
          }}
        />
      </Head>
      <div className="sec end">
        <div className="two rg">
          <div>
            <Section title="Before people notice">
              {quiet ? <p className="soft none">No alarm, and no money that waits.</p> : null}
              <Alarms list={alarmed} now={now} />
              <Receipts list={paid} more={more} now={now} />
              <WaitingMoney list={sent} now={now} />
            </Section>
            <Section title="New Macs">
              {added.places?.length === 0 ? <p className="soft none">Nobody waits for a yes.</p> : null}
              <NewMacs list={added} programs={programs.data?.machines} now={now} />
            </Section>
          </div>
          <div>
            <Section id="ask" title="They ask to come in">
              {wishes.error ? <Trouble>Who asks could not be loaded: {wishes.error}</Trouble> : null}
              {ask.places?.length === 0 ? <p className="soft none">Nobody asks.</p> : null}
              <ul className="list">
                {ask.places?.slice(0, FIRST).map((p) => (
                  <PersonRow key={p.key} place={p} now={now} list={ask} />
                ))}
              </ul>
              <p style={{ marginTop: 12 }}>
                <ButtonLink href="/people/asked" look="word">
                  {ask.open > FIRST ? `All ${ask.open} who ask` : "All who left an address"}
                </ButtonLink>
              </p>
            </Section>
            <Section title="Now">
              <Now programs={programs} macs={macs} balances={balances} everybody={everybody} />
            </Section>
            <Section title={newest ? `Version ${newest}` : "Version"}>
              {programs.data ? <VersionNow programs={programs.data} /> : null}
              {programs.error ? <Trouble>The versions could not be loaded: {programs.error}</Trouble> : null}
            </Section>
          </div>
        </div>
      </div>
    </>
  );
}
