"use client";

import * as React from "react";
import { useRouter } from "next/navigation";

import {
  Button, ButtonLink, Details, Foot, Head, PLACES, Progress, Rate, Receipt, Row, Rows, Section, short, signed, Steps, useSay, type Fact,
} from "@/design";
import { formatBytes } from "@/lib/format";
import type { Step } from "@/lib/getting-ready";
import type { HomeMac } from "@/lib/home/answer";
import { earns, inTrouble, kind, macSays, never, onThatDay, shareOf } from "@/lib/home/macs";
import { ofMac, useRan } from "@/lib/home/ran";
import { onMachine, type Pauses } from "@/lib/home/use-pauses";
import { useWorkspaceLink } from "@/lib/use-workspace";
import { useWallet } from "@/lib/wallet";
import { AskUs, canAsk } from "./look";
import { May } from "./may";
import { Headline, Picture, Question } from "./parts";
import { SameComputer } from "./same";
import { InternetLine, ShareSwitch } from "./share";
import { Agreed, NewTerms } from "./terms";
import { ByItself, NewVersion } from "./update";

/** What is done stands before what it does now. */
const steps = (looked: boolean) =>
  looked ? ["Connected", "ioGrid has looked at it", "It gets ready", "It earns"] : ["Connected", "It gets ready", "ioGrid looks at it, a day at most", "It earns"];

/** One Mac: what it does now, what it earned, what it may do, and all that its owner can do with it from any device. */
export function OneMac({ mac, pauses, switches, version, others }: { mac: HomeMac; pauses: Pauses; switches: boolean; version: string; others: boolean }) {
  const { earnings, again } = useWallet();
  const says = macSays(mac);
  const on = earns(mac);
  const brought = shareOf(mac.now, earnings?.share);
  const ask = canAsk(mac);
  const fresh = mac.state === "prepares" || mac.state === "checked";
  const looked = !!mac.about.check?.checked;
  return (
    <main id="page" tabIndex={-1} className="io has-bar outline-none">
      <Head
        tone={inTrouble(mac) ? "bad" : "sun"}
        on={on}
        picture={<Picture mac={mac} />}
        back={others ? { href: PLACES.macs, word: "All of them" } : undefined}
        title={<Headline mac={mac} />}
      >
        {brought > 0n ? <Rate nano={brought} per="so far" /> : null}
        <p className="what" role="status">
          {says.text}
        </p>
        {mac.doing ? <Doing name={mac.name} {...mac.doing} /> : null}
        {fresh && !(mac.state === "prepares" && mac.adds) ? <Steps steps={steps(looked)} now={mac.state === "prepares" && !looked ? 1 : 2} /> : null}
        {mac.state === "checked" && ask ? (
          <AskUs mac={mac} version={version} again={again} />
        ) : mac.state === "silent" || mac.state === "off" ? (
          <div className="row acts1">
            {mac.state === "silent" ? <LookAgain again={again} /> : <ButtonLink href="#on" plain>How to switch it on</ButtonLink>}
          </div>
        ) : null}
        <ShareSwitch mac={mac} pauses={pauses} />
      </Head>

      <SameComputer macs={[mac]} />
      {mac.state === "silent" ? <WhatToDo mac={mac} /> : null}
      <NewVersion mac={mac} switches={switches} again={again} />
      {/* Whoever asks us to look at it accepts them with that. */}
      {ask ? null : <NewTerms macs={[mac]} version={version} />}
      {ask && mac.state !== "checked" ? (
        <Section>
          <div className="card">
            <h2 className="h3">Let us look at it.</h2>
            <p className="soft">Phones and private apps come only to a Mac that ioGrid has looked at. Ask now, and it is done when the Mac is ready. The answer comes here within a day.</p>
            <AskUs mac={mac} version={version} again={again} />
          </div>
        </Section>
      ) : null}
      <WhatRan mac={mac} />
      <Section>
        <div className={never(mac) ? undefined : "two apart"}>
          <div>
            <InternetLine mac={mac} />
            {!mac.mac && never(mac) ? null : (
              <div className="mt-6">
                <Details title="Never do a kind of work" open={mac.state === "off" || !!mac.space || never(mac) || !!mac.about.only}>
                  <div style={{ color: "var(--fg)" }}>
                    <May mac={mac} again={again} />
                  </div>
                </Details>
              </div>
            )}
          </div>
          {never(mac) ? null : <WhenNot mac={mac} />}
        </div>
      </Section>
      <ThisMac mac={mac} version={version} again={again} others={others} />
      <Foot />
    </main>
  );
}

/** What it does while it gets ready. Some of its steps say how far they are. */
function Doing({ name, text, percent }: Step & { name: string }) {
  return (
    <div className="mt-4">
      <p>
        Now: <b>{text}</b>
        {percent === undefined ? null : `, ${percent} %`}
      </p>
      <Progress label={`${name} gets ready, this step`} value={percent} />
    </div>
  );
}

function LookAgain({ again }: { again: () => void }) {
  const say = useSay();
  return (
    <Button
      onClick={() => {
        again();
        say("We ask it again. This page says so as soon as it is back.");
      }}
    >
      Look again now
    </Button>
  );
}

function WhatToDo({ mac }: { mac: HomeMac }) {
  const it = kind(mac);
  return (
    <Section title="What you can do">
      <ol className="ol mt-6">
        <li>
          <b>Wake it</b>
          <p className="soft">{mac.mac ? "Is it on, is a MacBook open? A Mac that sleeps gives no sign." : "Is it on and awake?"}</p>
        </li>
        <li>
          <b>Look at its internet</b>
          <p className="soft">Open any page on it.</p>
        </li>
        <li>
          <b>Sign in on it once</b>
          <p className="soft">{`After a restart a ${it} may wait for its password. ioGrid then starts by itself.`}</p>
        </li>
      </ol>
      <p className="soft mt-6">
        When it is back it goes on by itself, and this page says so. Have you taken the ioGrid program off it? Then take the {it} out below, too.
      </p>
    </Section>
  );
}

/** What it earned in this month, and the last things that ran on it. */
function WhatRan({ mac }: { mac: HomeMac }) {
  const { earnings } = useWallet();
  const link = useWorkspaceLink();
  const ran = useRan();
  if (!ran) return null;
  const { sum, coming, list } = ofMac(mac, ran, earnings?.share);
  if (list.length === 0 && never(mac)) return null;
  return (
    <Section
      title="What ran on it"
      more={
        sum > 0n ? (
          <p data-testid="earned">
            <b>{short(sum)} GRID</b> {ran.span}
            {coming > 0n ? (coming < sum ? <>, {short(coming)} of it on its way</> : ", on its way") : null}
          </p>
        ) : undefined
      }
    >
      {list.length === 0 ? (
        <p className="soft mt-3">Nothing {ran.span} yet. Each phone and each app of others stands here, with what it brought.</p>
      ) : (
        <>
          <Rows label="What ran on it">
            {list.slice(0, 8).map((w) => (
              <Row key={w.id} title={w.what} more={w.when}>
                {w.amount === null ? (
                  <span className="soft">{w.note}</span>
                ) : (
                  <span className="amt in2">
                    {signed(w.amount)}
                    {w.note ? <small>{w.note}</small> : null}
                  </span>
                )}
              </Row>
            ))}
          </Rows>
          <p className="mt-2">
            <ButtonLink look="word" href={link(PLACES.balance)}>
              All that came in and went out
            </ButtonLink>
          </p>
        </>
      )}
    </Section>
  );
}

function WhenNot({ mac }: { mac: HomeMac }) {
  return (
    <div>
      <h2>When it takes no work</h2>
      <Rows>
        <Row title="You switch it off" more="One press, from any device. It goes on while you work at it, so switch it off when you need all of it." />
        <Row
          title="Its disk is nearly full"
          more={mac.space ? `${mac.space.free} GB are free now. With enough room it goes on by itself.` : "With enough room it goes on by itself."}
        />
        <Row title="It sleeps, or is off" more="Then it is silent, and nothing of what it earned gets lost." />
      </Rows>
    </div>
  );
}

/** What it is, its versions, what it reports, and the way to take it out. */
function ThisMac({ mac, version, again, others }: { mac: HomeMac; version: string; again: () => void; others: boolean }) {
  const say = useSay();
  const router = useRouter();
  const [out, setOut] = React.useState(false);
  const { about } = mac;
  const it = kind(mac);
  const facts = [
    ["Chip", [about.chip, about.processors && `${about.processors} processors`].filter(Boolean).join(", ")],
    ["Memory", about.memory && `${about.memory} GB`],
    ["System", about.system],
    ["ioGrid on it", about.version && `version ${about.version}${about.program?.state === "current" ? ", the newest" : ""}`],
    ["Looked at by ioGrid", about.check && (about.check.checked ? "yes: phones and private apps may run on it" : "not yet")],
    ["Its load now", about.load && `${about.load.processors} % of its processors, ${about.load.memory} % of its memory`],
    ["Internet this month", about.traffic > 0 && formatBytes(about.traffic)],
    ["Last sign", mac.seen && onThatDay(mac.seen)],
    ["In your account", about.added && `since ${onThatDay(about.added)}`],
    ["Its name in the network", about.technical],
  ].flatMap(([name, value]): Fact[] => (value ? [{ name: String(name), value }] : []));

  return (
    <Section title={`This ${it}`}>
      <Rows>
        <ByItself mac={mac} again={again} />
        <Row title="What it reports" more="When it paused, when it went on, and requests that looked suspicious.">
          <ButtonLink look="line" small href={`${PLACES.macs}/reports`} about={`of what ${mac.name} reports`}>
            See the list
          </ButtonLink>
        </Row>
        <Row title="Take it out of ioGrid" more="What it earned stays yours, and so does its history.">
          <Button look="line" small about={mac.name} onClick={() => setOut(true)}>
            Take it out
          </Button>
        </Row>
      </Rows>
      <div className="mt-6">
        <Details title={`What this ${it} is`}>
          <Receipt facts={facts} />
        </Details>
      </div>
      <p className="mt-6">
        <ButtonLink look="line" href={`${PLACES.macs}/new`}>
          Add another computer
        </ButtonLink>
      </p>
      <Question
        open={out}
        title={`Take ${mac.name} out of ioGrid?`}
        points={[
          "It gets no more work. A phone or an app that runs on it ends at once.",
          "What it has earned stays yours.",
          <React.Fragment key="program">
            The program stays on it until you remove it there: <code>iogridd uninstall</code>
          </React.Fragment>,
          mac.state === "stopped"
            ? "ioGrid has stopped it. Taking it out and connecting it again does not end that."
            : `You can connect it again at any time.${about.check?.checked ? " ioGrid then looks at it anew." : ""}`,
        ]}
        yes="Take it out"
        no="Keep it"
        call={() => onMachine.remove(mac.id)}
        done={() => {
          say(`${mac.name} is out of ioGrid. What it earned stays yours.`);
          again();
          router.replace(others ? PLACES.macs : PLACES.home);
        }}
        onClose={() => setOut(false)}
      />
      <Agreed mac={mac} version={version} />
    </Section>
  );
}
