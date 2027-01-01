"use client";

import * as React from "react";
import Link from "next/link";
import type { Route } from "next";
import { useRouter } from "next/navigation";

import { Button, ButtonLink, Foot, Head, PLACES, Section, short, signed } from "@/design";
import type { HomeMac } from "@/lib/home/answer";
import { count, earns, inTrouble, macSays, macsSay, press, shareOf } from "@/lib/home/macs";
import { ofMac, useRan } from "@/lib/home/ran";
import { usePauses, type Pauses } from "@/lib/home/use-pauses";
import { useWallet } from "@/lib/wallet";
import { OneMac } from "./one";
import { PauseButton, Picture } from "./parts";
import { SameComputer } from "./same";
import { NewTerms } from "./terms";

const NEW = `${PLACES.macs}/new`;

/**
 * My computers. One: its page. Several: the list, and each has its page. None: the way to connect the first one.
 * `id`: the page of this one. `switches`: see programHasSwitches(). `version`: of the terms for owners that the website shows.
 */
export function Macs({ id, switches, version }: { id?: string; switches: boolean; version: string }) {
  const read = useWallet();
  const router = useRouter();
  const pauses = usePauses(read);
  const { macs } = pauses;
  const none = macs?.length === 0;
  // Whoever took his last one out goes home. He does not have to connect the next one.
  const had = React.useRef(false);
  if (macs?.length) had.current = true;
  React.useEffect(() => {
    if (none) router.replace(had.current ? PLACES.home : NEW);
  }, [none, router]);

  if (!macs) {
    return (
      <Plain title={read.loading ? "One moment" : "Your computers do not answer right now."} busy={read.loading}>
        {read.loading ? null : <p className="lead mt-3">What they earned is safe. We ask again by ourselves.</p>}
      </Plain>
    );
  }
  if (none) return <Plain title="One moment" busy />;
  const mac = id ? macs.find((m) => m.id === id) : macs.length === 1 ? macs[0] : undefined;
  if (mac) return <OneMac key={mac.id} mac={mac} pauses={pauses} switches={switches} version={version} others={macs.length > 1} />;
  if (id) {
    return (
      <Plain title="This computer is not in your account.">
        <p className="lead mt-3">It was taken out, or it belongs to another account.</p>
        <p className="mt-6">
          <ButtonLink href={PLACES.macs}>See your computers</ButtonLink>
        </p>
      </Plain>
    );
  }
  return <List macs={macs} pauses={pauses} version={version} />;
}

const Plain = ({ title, busy, children }: { title: string; busy?: boolean; children?: React.ReactNode }) => (
  <main id="page" tabIndex={-1} className="io has-bar outline-none" aria-busy={busy}>
    <Head tone="sun" title={title}>
      {children}
    </Head>
    <Foot />
  </main>
);

/** The silent ones first: somebody has to do something there. */
const inOrder = (macs: HomeMac[]) => [...macs].sort((a, b) => Number(inTrouble(b)) - Number(inTrouble(a)) || Number(earns(b)) - Number(earns(a)));

function List({ macs, pauses, version }: { macs: HomeMac[]; pauses: Pauses; version: string }) {
  const { earnings } = useWallet();
  const ran = useRan();
  const on = macs.some(earns);
  const brought = shareOf(macs.flatMap((m) => m.now), earnings?.share);
  const can = macs.filter((m) => press(m) === "pause");
  const here = macs.filter((m) => press(m) === "go on");
  return (
    <main id="page" tabIndex={-1} className="io has-bar outline-none">
      <Head tone="sun" on={on} title={macsSay(macs)} lead={brought > 0n ? `${signed(brought)} so far with what runs on them now.` : undefined}>
        <div className="row acts1">
          {can.length > 1 ? (
            <Button busy={pauses.busy.length > 0} onClick={() => pauses.press(can, true)}>
              Pause them all
            </Button>
          ) : here.length > 1 ? (
            <Button busy={pauses.busy.length > 0} onClick={() => pauses.press(here, false)}>
              Let them all go on
            </Button>
          ) : null}
          <ButtonLink look="line" href={NEW}>
            Add another computer
          </ButtonLink>
        </div>
      </Head>
      <SameComputer macs={macs} />
      <NewTerms macs={macs} version={version} />
      <Section>
        <ul className="list big" aria-label={`${count(macs.length)} of them`}>
          {inOrder(macs).map((m) => {
            const { before, is, text } = macSays(m);
            const sum = ran && ofMac(m, ran, earnings?.share).sum;
            const at = `${PLACES.macs}/${m.id}` as Route;
            const news = m.about.program?.wanted && !m.about.program.wanted.go ? ` Version ${m.about.program.wanted.version} is there.` : "";
            return (
              <li className="stk" key={m.id}>
                <Link className="macs" href={at} tabIndex={-1} aria-hidden="true">
                  <Picture mac={m} />
                </Link>
                <div className="w">
                  <b>
                    <Link href={at}>
                      {before} {m.name}
                      {is ? ` ${is}` : "."}
                    </Link>
                  </b>
                  <span>
                    {text}
                    {news}
                  </span>
                </div>
                <div className="row">
                  {ran && sum ? (
                    <span className="amt">
                      {short(sum)}
                      <small>{ran.span}</small>
                    </span>
                  ) : null}
                  <PauseButton mac={m} pauses={pauses} look="line" small />
                </div>
              </li>
            );
          })}
        </ul>
        <p className="mt-6">
          <ButtonLink look="word" href={`${PLACES.macs}/reports`}>
            What they report
          </ButtonLink>
        </p>
      </Section>
      <Foot />
    </main>
  );
}
