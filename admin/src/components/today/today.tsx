"use client";

import * as React from "react";
import { useRouter } from "next/navigation";
import type { Route } from "next";

import { Button, ButtonLink, Head, Row, Rows, Section, Trouble } from "@/design";
import { useNow } from "@/lib/look";
import { ago, numberWord } from "@/lib/words";

import { askingForApp, people, useWishes } from "../asked/people";
import { ASKING, PersonRow } from "../asked/row";
import { useMacs, usePrograms, waiting } from "../macs/macs";
import { NEW_MACS, NewMacs } from "../macs/new-macs";
import { Alarms, ALARMS, useAlarms } from "../money/alarms";
import { useBalances } from "../money/balances";
import { Receipts, RECEIPTS, useReceipts } from "../money/receipts";
import { MONEY, useWaitingMoney, WaitingMoney } from "../money/waiting-money";
import { openWords, useOpenMisuse } from "../network/misuse";
import { search } from "../people/find";
import { needing, useRequests, waitWords } from "../people/requests";
import { Find } from "../people/search";
import { Nothing, Steady, useStanding, useSteady } from "../standing";
import { Now, version, VersionNow } from "./now";

/** So many who ask stand here, and so many more with each press; all of them on their own page. */
const FIRST = 6;
/** How often it looks at what has days and not minutes: requests about personal data, reports of misuse. */
const RARELY = 600_000;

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
  const requests = useRequests(RARELY);
  const misuse = useOpenMisuse(RARELY);
  const alarmed = useStanding(alarms, ALARMS);
  const paid = useStanding(receipts, RECEIPTS);
  const sent = useStanding(money, MONEY);
  const added = useStanding(macs, NEW_MACS);
  const ask = useStanding(wishes, ASKING);
  const { show } = useSteady();
  const [most, setMost] = React.useState(FIRST);

  const everybody = wishes.data && people(wishes.data.wishes);
  const forApp = everybody && askingForApp(everybody).length;
  const looks = [alarms, receipts, money, macs, wishes, requests, misuse];
  const answers = requests.data && needing(requests.data.requests).length;
  const misused = misuse.data && misuse.data.reports.length;
  const trouble = looks.some((look) => look.error);
  const title = headline(
    [
      alarms.data && alarms.data.alarms.length,
      receipts.data && receipts.data.all - receipts.data.receipts.filter((r) => !r.may_book && !r.may_close).length,
      money.data && Math.max(money.data.all, money.data.money.length),
      macs.data && waiting(macs.data.macs).length,
      ask.places && Math.min(1, ask.open),
      forApp && 1,
      answers,
      misused,
    ],
    trouble,
  );
  // Not these two: they look rarely, and would make the rest seem old.
  const times = looks.filter((look) => look !== requests && look !== misuse).map((look) => look.at);
  const at = times.includes(null) ? null : Math.min(...(times as number[]));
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
              {trouble ? null : <Nothing in={[alarmed, paid, sent]}>No alarm, and no money that waits.</Nothing>}
              <Alarms list={alarmed} now={now} />
              <Receipts list={paid} more={more} now={now} />
              <WaitingMoney list={sent} now={now} />
              {answers ? (
                <Rows>
                  <Row title="Requests about personal data" more={`${waitWords(requests.data!.requests, now)}.`}>
                    <ButtonLink href="/people/requests" look="line" small about="the requests about personal data">
                      Open
                    </ButtonLink>
                  </Row>
                </Rows>
              ) : null}
              {misused ? (
                <Rows>
                  <Row title="Reports of misuse" more={`${openWords(misuse.data!.reports, now)}.`}>
                    <ButtonLink href="/network/misuse" look="line" small about="the reports of misuse">
                      Open
                    </ButtonLink>
                  </Row>
                </Rows>
              ) : null}
            </Section>
            <Section title="New Macs">
              <Nothing in={[added]}>Nobody waits for a yes.</Nothing>
              <NewMacs list={added} programs={programs.data?.machines} now={now} />
            </Section>
          </div>
          <div>
            <Section id="ask" title="They ask to come in">
              {wishes.error ? <Trouble>Who asks could not be loaded: {wishes.error}</Trouble> : null}
              <Nothing in={[ask]}>Nobody asks.</Nothing>
              <ul className="list">
                {ask.places?.slice(0, most).map((p) => (
                  <PersonRow key={p.key} place={p} now={now} list={ask} />
                ))}
              </ul>
              <div className="row" style={{ marginTop: 12 }}>
                {/* An answered row keeps its place, so the next ones do not come up by themselves. */}
                {ask.places?.slice(most).some((p) => p.line === null) ? (
                  <Button
                    small
                    look="line"
                    onClick={() => {
                      setMost((n) => n + FIRST);
                      show();
                    }}
                  >
                    Show more who ask
                  </Button>
                ) : null}
                <ButtonLink href="/people/asked" look="word">
                  {ask.open > most ? `All ${ask.open} who ask` : "All who left an address"}
                </ButtonLink>
              </div>
              {forApp ? (
                <Rows>
                  <Row title="Ask for the app on the iPhone" more={`${numberWord(forApp)} ${forApp === 1 ? "person" : "people"}, invited already.`}>
                    <ButtonLink href="/people/asked" look="line" small about="who asks for the app on the iPhone">
                      Open
                    </ButtonLink>
                  </Row>
                </Rows>
              ) : null}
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
