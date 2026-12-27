"use client";

import * as React from "react";
import { useRouter } from "next/navigation";
import type { Route } from "next";

import { ButtonLink, Head, Section, Trouble } from "@/design";
import { useNow } from "@/lib/look";
import { ago, numberWord } from "@/lib/words";

import { asking, people, useWishes } from "../asked/people";
import { DoneRows, PersonRow } from "../asked/row";
import { useDone } from "../cases";
import { useMacs, usePrograms, waiting } from "../macs/macs";
import { NewMacs } from "../macs/new-macs";
import { Alarms, useAlarms } from "../money/alarms";
import { useBalances } from "../money/balances";
import { Receipts, useReceipts } from "../money/receipts";
import { useWaitingMoney, WaitingMoney } from "../money/waiting-money";
import { search } from "../people/find";
import { Find } from "../people/search";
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
 * that nothing is there. Every part looks anew by itself (lib/look.ts).
 */
export function Today() {
  const now = useNow();
  const router = useRouter();
  const alarms = useAlarms();
  const { look: receipts, more } = useReceipts();
  const money = useWaitingMoney();
  const macs = useMacs();
  const wishes = useWishes();
  const balances = useBalances();
  const programs = usePrograms();
  const invited = useDone(wishes.at);

  const everybody = wishes.data && people(wishes.data.wishes);
  const ask = everybody && asking(everybody).filter((p) => !invited.hides(p.mail));
  const looks = [alarms, receipts, money, macs, wishes];
  const trouble = looks.some((look) => look.error);
  const title = headline(
    [
      alarms.data && alarms.data.alarms.length,
      receipts.data && receipts.data.all - receipts.data.receipts.filter((r) => !r.may_book && !r.may_close).length,
      money.data && Math.max(money.data.all, money.data.money.length),
      macs.data && waiting(macs.data.macs).length,
      ask && Math.min(1, ask.length),
    ],
    trouble,
  );
  const times = looks.map((look) => look.at);
  const at = times.includes(null) ? null : Math.min(...(times as number[]));
  const quiet =
    alarms.data?.alarms.length === 0 && !receipts.data?.receipts.length && !money.data?.money.length && !trouble && receipts.data && money.data;
  const newest = programs.data && version(programs.data).newest;

  return (
    <>
      <Head
        title={title}
        lead={
          <>
            {ask?.length ? (
              <>
                <a href="#ask">
                  {numberWord(ask.length)} {ask.length === 1 ? "person asks" : "people ask"} to come in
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
              <Alarms look={alarms} now={now} />
              <Receipts look={receipts} more={more} now={now} />
              <WaitingMoney look={money} now={now} />
            </Section>
            <Section title="New Macs">
              {macs.data && waiting(macs.data.macs).length === 0 ? <p className="soft none">Nobody waits for a yes.</p> : null}
              <NewMacs look={macs} programs={programs.data?.machines} now={now} />
            </Section>
          </div>
          <div>
            <Section id="ask" title="They ask to come in">
              {wishes.error ? <Trouble>Who asks could not be loaded: {wishes.error}</Trouble> : null}
              {ask?.length === 0 ? <p className="soft none">Nobody asks.</p> : null}
              <ul className="list">
                <DoneRows done={invited} />
                {ask?.slice(0, FIRST).map((p) => (
                  <PersonRow key={p.mail} person={p} now={now} done={invited} again={wishes.again} />
                ))}
              </ul>
              <p style={{ marginTop: 12 }}>
                <ButtonLink href="/people/asked" look="word">
                  {ask && ask.length > FIRST ? `All ${ask.length} who ask` : "All who left an address"}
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
