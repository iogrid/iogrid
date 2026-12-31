import type { Metadata, Route } from "next";
import Link from "next/link";

import { BEFORE } from "@/content/before-switches";
import { CONNECTION_OF_A_MAC, GRID_DOLLARS, MAC_NEEDS_WORDS, OWNER_MINUTE, OWNER_PERCENT, ownerDay, OWNERS_ARE_PAID, TEST_MONEY } from "@/content/products";
import { ButtonLink, Details, OsSign, Row, Rows, Section, type Os } from "@/design";
import { isClosed } from "@/lib/closed";
import { ask, MY } from "@/lib/door";
import { programHasSwitches } from "@/lib/hosts";
import { ComeIn } from "@/outside/come-in";
import { Outside } from "@/outside/frame";

export const metadata: Metadata = {
  title: "Share your computer",
  description: `One command on your Mac, by invitation. ${OWNERS_ARE_PAID}`,
};

const STEPS = [
  ["Run one command", "Sign in, copy one line, and run it on your computer. It is a single program, and one command takes it away again."],
  ["Say what it may do", "You choose at the computer itself: phones, app builds, or nothing yet. Then it gets ready by itself, for an hour or more."],
  ["It earns", "When somebody opens a phone or builds an app, by invitation, your Mac does it, and your share comes into your balance."],
] as const;

const computers = (switches: boolean): [os: Os, name: string, state: string, more: string][] => [
  ["mac", "Mac", "Earns today, by invitation", switches ? `It needs ${MAC_NEEDS_WORDS}` : BEFORE.mac],
  ["win", "Windows", "Connects today, earns nothing yet", "Its work is coming: websites, bots and AI models, each only after your yes."],
  ["linux", "Linux", "Connects today, earns nothing yet", "Its work is coming here too, also for a small computer that is always on."],
];

const ON_OR_OFF =
  "Others use your computer only for what you have switched on, and you can stop it at any time. Limits on hours or on the processor are not there yet.";
const SLOWER =
  "It can. While a build or a phone runs, it takes most of the processors and a part of your internet connection, also while you use the Mac. Press Pause whenever that is in your way.";

/** /providers: what somebody's own computer does for others, what it brings, and what stays in his hands. */
export default function ProvidersPage() {
  const closed = isClosed();
  const switches = programHasSwitches();
  return (
    <Outside left="#1f1200" right="#1f1200">
      <section className="earn first">
        <div className="in1 two mid">
          <div>
            <h1>Your Mac earns while you do something else.</h1>
            <p className="lead">
              It opens phones and builds apps for others, by invitation. {OWNER_PERCENT}&nbsp;% of what they spend on it is yours.
            </p>
            <div className="row">
              <ButtonLink href={MY.newMac}>{closed ? "I have an invitation" : "Share a computer"}</ButtonLink>
              {closed ? (
                <ButtonLink look="line" href={ask("mac")}>
                  Ask for an invitation
                </ButtonLink>
              ) : null}
            </div>
          </div>
          <div className="brings">
            <p>A phone that somebody has open for one hour a day brings you</p>
            <p className="num">{ownerDay(60)}</p>
            <p>
              <b>GRID a day.</b> An app build brings {OWNER_MINUTE} for each minute. 1 GRID stands for {GRID_DOLLARS} dollars. {TEST_MONEY}{" "}
              <Link href={"/prices" as Route}>All prices</Link>
            </p>
          </div>
        </div>
      </section>

      <section className="sec">
        <h2 className="h1">Three steps.</h2>
        <ol className="cards">
          {STEPS.map(([title, more], i) => (
            <li key={title} className="one1 plain">
              <div className="tx">
                <p className="num">{i + 1}</p>
                <h3>{title}</h3>
                <p>{more}</p>
              </div>
            </li>
          ))}
        </ol>
      </section>

      <section className="sec">
        <h2 className="h1">Which computers?</h2>
        <ul className="cards">
          {computers(switches).map(([os, name, state, more]) => (
            <li key={os} className="one1 plain">
              <div className="tx">
                <OsSign os={os} />
                <h3>{name}</h3>
                <p>
                  <b>{state}</b>
                </p>
                <p>{more}</p>
              </div>
            </li>
          ))}
        </ul>
      </section>

      <section className="sec">
        <div className="two">
          <h2 className="h1">You stay in charge.</h2>
          <Rows>
            <Row title="On or off" more={switches ? ON_OR_OFF : BEFORE.onOrOff} />
            <Row title="Your home stays closed" more="What runs for others reaches the public internet only: never your files, never the other things in your home, and no mail servers." />
            <Row title="Your internet connection" more={switches ? CONNECTION_OF_A_MAC : BEFORE.connection} />
            <Row title="Every connection listed" more="You see what has passed through your computer: what kind, for whom, and where it went." />
          </Rows>
        </div>
      </section>

      <Section title="Asked often">
        <div style={{ marginTop: 16 }}>
          <Details title="Does it slow my computer down?">
            {switches ? SLOWER : BEFORE.slower}
          </Details>
          <Details title="Can somebody see who I am?">
            No. Who uses your computer sees neither your name nor your address, only the region that it is in.
          </Details>
          <Details title="What if somebody asks me about a connection?">
            Your list shows when it was, where it went and for whom. Write to us, and we help you with it.
          </Details>
        </div>
      </Section>

      <ComeIn closed={closed} wants="mac" />
    </Outside>
  );
}
