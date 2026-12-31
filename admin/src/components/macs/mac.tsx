"use client";

import * as React from "react";
import Link from "next/link";
import type { Route } from "next";

import { Button, Facts, Head, Machine, Section, Trouble } from "@/design";
import { useNow } from "@/lib/look";
import { ago, sentence, when } from "@/lib/words";

import { Done } from "../cases";
import { pageOf } from "../people/find";
import { AnswerSheet, type Kind } from "./answer";
import { Happens } from "./happens";
import { type Earned, earnedWords, readEarned, stateOf, statusOf } from "./list";
import { idOf, MOST_MACS, nameOf, useMacs, usePrograms, waits } from "./macs";
import { MacFacts } from "./new-macs";
import { howFar } from "./orders";
import { isGone, TakeOut } from "./take-out";

/** One machine: what it is, whether it may work and what one can do about that, what it brought, and what it does. */
export function OneMac({ id }: { id: string }) {
  const look = useMacs();
  const programs = usePrograms();
  const now = useNow();
  const [earned, setEarned] = React.useState<Earned | null>();
  const [kind, setKind] = React.useState<Kind | null>(null);
  const [said, setSaid] = React.useState<string | null>(null);
  const [out, setOut] = React.useState(false);
  React.useEffect(() => {
    readEarned(id).then(setEarned, () => setEarned(null));
  }, [id]);

  const macs = look.data?.macs ?? [];
  const mac = macs.find((m) => idOf(m) === id);
  const program = programs.data?.machines.find((p) => p.provider_id === id);
  const owner = mac?.ownerUserId?.value;
  const state = mac && stateOf(mac);
  const check = mac?.buildCheck;

  return (
    <>
      <Head
        title={
          mac ? (
            <span className="withos">
              <Machine platform={mac.hostInfo?.platform} name={nameOf(mac)} model={mac.hostInfo?.model} />
              {nameOf(mac)}
            </span>
          ) : look.data ? "A Mac that is not in the list" : "A Mac"
        }
        lead={mac ? `${sentence(state!.says)} Heard ${ago(mac.lastSeenAt, now)}.` : look.error ? "It could not be looked at." : look.data ? id : "It is being looked at."}
        back={{ href: "/people/macs", word: "Macs" }}
      />
      <div className="sec end">
        {look.error ? <Trouble>The Macs could not be loaded: {look.error}</Trouble> : null}
        {look.data && !mac ? (
          <p className="soft">
            {look.data.more ? `There are more machines than the ${MOST_MACS} that can be named at once, so it may be there all the same.` : "No machine has this number."} What it did would stand
            below.
          </p>
        ) : null}
        <div className="two rg first">
          <div>
            {mac ? (
              <Section title="What it is">
                <MacFacts mac={mac} all={macs} program={program} now={now} />
                {owner ? (
                  <p style={{ marginTop: 16 }}>
                    <Link href={pageOf({ user: owner }) as Route}>See its owner</Link>
                  </p>
                ) : null}
              </Section>
            ) : null}
          </div>
          <div className="side">
            {mac ? (
              <Section title="May it work?">
                {said ? <Done>{said}</Done> : null}
                <p className="none">
                  <b style={state!.bad ? { color: "var(--bad)" } : undefined}>{sentence(state!.says)}</b>{" "}
                  <span className="soft">
                    {check?.answeredAt ? `Answered ${when(check.answeredAt)}.` : check?.askedAt ? `Its owner asked ${when(check.askedAt)}.` : "Its owner has not asked."}
                    {check?.checked && check.reason ? ` Its owner reads: ${check.reason}` : ""}
                  </span>
                </p>
                <div className="row" style={{ marginTop: 16 }}>
                  {waits(mac) ? (
                    <>
                      <Button onClick={() => setKind("yes")}>Let it work</Button>
                      <Button look="line" onClick={() => setKind("no")}>
                        Not yet, and why
                      </Button>
                    </>
                  ) : check?.checked ? (
                    <Button look="line" onClick={() => setKind("back")}>
                      Take the yes back
                    </Button>
                  ) : null}
                </div>
              </Section>
            ) : null}
            <Section title="What it brought">
              <Facts facts={[{ name: "Settled on the chain", value: earnedWords(earned) }]} />
            </Section>
            {mac ? (
              <Section title="Its state">
                <Facts
                  facts={[
                    statusOf(mac) ? { name: "For work", value: statusOf(mac) } : null,
                    mac.removedAt ? { name: "Taken out", value: when(mac.removedAt) } : null,
                    program && { name: "People on it now", value: program.customers },
                    program && { name: "Its program", value: howFar(program), bad: program.state === "failed" },
                    program?.why ? { name: "Why", value: program.why } : null,
                  ]}
                />
                {programs.error ? <Trouble>What its program says could not be loaded: {programs.error}</Trouble> : null}
                {isGone(mac, now) ? (
                  <div className="row" style={{ marginTop: 16 }}>
                    <Button look="line" onClick={() => setOut(true)}>
                      Take it out
                    </Button>
                  </div>
                ) : null}
              </Section>
            ) : null}
          </div>
          <div>
            <Happens id={id} />
          </div>
        </div>
      </div>
      <TakeOut
        mac={out && mac ? mac : null}
        onClose={() => setOut(false)}
        onDone={(says) => {
          setSaid(says);
          setOut(false);
          void look.again();
        }}
      />
      <AnswerSheet
        ask={mac && kind ? { mac, kind } : null}
        onClose={() => setKind(null)}
        onDone={(says) => {
          setSaid(says);
          setKind(null);
          void look.again();
        }}
      />
    </>
  );
}
