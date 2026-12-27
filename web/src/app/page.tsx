import type { Metadata, Route } from "next";
import Link from "next/link";
import { redirect } from "next/navigation";

import { OWNER_PERCENT, TEST_MONEY } from "@/content/products";
import { ButtonLink, Details, Field, Flow, MacDrawing, Row, Rows, Section } from "@/design";
import { auth } from "@/lib/auth";
import { isClosed } from "@/lib/closed";
import { ask, door, MY } from "@/lib/door";
import { hasSession } from "@/lib/has-session";
import { START } from "@/lib/landing";
import { FirstLook } from "@/outside/first-look";
import { Outside } from "@/outside/frame";
import { WhatAPhoneCosts, WhatWorksToday } from "@/outside/sections";
import { SHOWN } from "@/outside/shown";
import { Uses } from "@/outside/uses";
import { SmallPhone, Watch } from "@/outside/watch";

export const metadata: Metadata = {
  title: { absolute: "ioGrid: share your computer, use what others share" },
  description:
    "One network of people’s own computers. By invitation: an iPhone or Android in your browser, and app builds. They run on the Macs of people who earn with them. Test money today.",
};

/** What somebody wants a second phone for. */
const USES = ["Try your app on an iPhone you do not own.", "Show it to a friend with a link.", "Keep a second phone."];

/**
 * The public page: what somebody can share and what he can use, as Home shows it, then what runs today. While
 * ioGrid is closed its button asks for an invitation, for every other one would end at a shut door.
 */
export default async function PublicPage() {
  if ((await hasSession()) && (await auth())?.user) redirect(START as Route);
  const closed = isClosed();
  return (
    <Outside left="var(--public-left)" right="#fff">
      <FirstLook closed={closed} />

      <section className="sec">
        <h2 className="h1">Two of the five run today.</h2>
        <p className="lead" style={{ margin: "14px 0 40px" }}>
          Phones and app builds, by invitation. Both run on Macs. Here is a phone.
        </p>
      </section>
      <div className="stage pub" id={SHOWN}>
        <Field tone="night" on aria-label="A phone in your browser">
          <h2>A phone in your browser.</h2>
          <ul className="say">
            {USES.map((use) => (
              <li key={use}>{use}</li>
            ))}
          </ul>
          <Watch
            size={6.5}
            below={<p className="pr">0.5 GRID, 4 cents, for each of the first 20 minutes of a day. Then nearly nothing.</p>}
          >
            {closed ? (
              <ButtonLink href={ask("phone")}>Ask for an invitation</ButtonLink>
            ) : (
              <ButtonLink href={door(MY.phones)}>Open a phone</ButtonLink>
            )}
          </Watch>
        </Field>
        <div className="plate">
          <p className="cost">
            <b className="num">0.5</b>
            <span>GRID, 4 cents, for each of the first 20 minutes of a day. Then nearly nothing.</span>
          </p>
        </div>
        <Field tone="sun" on aria-label="Your Mac earns">
          <h2>Your Mac earns while it rests.</h2>
          <p className="say">Other people’s phones run on it. You get {OWNER_PERCENT}{"\u00a0"}% of what they pay.</p>
          <div className="acts">
            <ButtonLink href={closed ? ask("mac") : MY.newMac} about={closed ? "with my Mac" : undefined}>
              {closed ? "Ask for an invitation" : "Share my Mac"}
            </ButtonLink>
          </div>
          <div className="macp">
            <MacDrawing width={312} lit />
          </div>
        </Field>
        <div className="lk a field night on">
          <Flow kind="o" on />
        </div>
        <div className="lk b field sun on">
          <Flow kind="i" on />
        </div>
      </div>

      <section className="sec">
        <Uses />
      </section>

      <section className="sec">
        <div className="two mid">
          <div>
            <h2 className="h1">Do both. It is one balance.</h2>
            <p className="lead" style={{ marginTop: 16 }}>
              What your Mac earns opens your phones. You see it on one page, and you never change sides.
            </p>
          </div>
          <div
            className="trio"
            role="img"
            aria-label="What the Mac earns and what the phone costs meet in one balance"
          >
            <Field as="div" tone="sun" on>
              <MacDrawing width={104} lit />
              <b>+0.43</b>
              <span>a minute</span>
            </Field>
            <div className="c">
              <b className="num">178</b>
              <span>GRID</span>
            </div>
            <Field as="div" tone="night" on>
              <SmallPhone size={2.1} />
              <b>−0.5</b>
              <span>a minute</span>
            </Field>
          </div>
        </div>
      </section>

      <WhatAPhoneCosts />

      <section className="sec">
        <div className="two">
          <div>
            <h2 className="h1">Your Mac stays yours.</h2>
            <div style={{ marginTop: 30, color: "var(--i)" }}>
              <MacDrawing look="studio" width={210} lit />
            </div>
          </div>
          <Rows>
            <Row
              title="You choose what runs on it"
              more="We look at each piece of work before it runs, and what you do not switch on never runs."
            />
            <Row title="You can pause it" more="From any device, whenever you like. It takes no work when its disk is nearly full." />
            <Row title="You see all of it" more="What kind of work, how long, how much data, what it earned." />
          </Rows>
        </div>
      </section>

      <WhatWorksToday />

      <Section title="Asked often">
        <div style={{ marginTop: 16 }}>
          {closed ? (
            <Details title="Who may come in?">
              Today people with an invitation. <Link href={ask() as Route}>Ask for yours</Link>: a person reads it, and we write to
              you.
            </Details>
          ) : null}
          <Details title="Which apps can I bring?">
            Your own app, as a file, and only if you like: the phone has a browser without it, and an app can come later. For Android it
            ends in .apk. For an iPhone it is a .zip that your tool builds for ioGrid: an app made for a real iPhone does not run here.
          </Details>
          <Details title="Is there an App Store on it?">No, and no Play Store. You bring your own app as a file. One that you bought in a store does not run on it.</Details>
          <Details title="Can it make calls?">No. It has the internet, but no phone number and no text messages.</Details>
          <Details title="What is GRID?">
            The money inside ioGrid. 1 GRID stands for 0.08 dollars. {TEST_MONEY}
          </Details>
          <Details title="Why do the first 20 minutes cost more?">
            To start a phone is the hard part for a Mac. Once it runs, it costs next to nothing to leave it on. Each phone has a day of
            its own: 24 hours from its first minute. The next day begins with 20 dear minutes again.
          </Details>
          <Details title="Can the owner of the Mac look into my phone?">
            We look at each Mac before others may use it. Still, it is somebody’s computer: someone who tries hard could look in. Use no
            passwords there that matter elsewhere.
          </Details>
          <Details title="Which Macs can earn today?">
            Macs with an Apple chip and 16 GB of memory. One with 8 GB runs Android phones, one at a time, and neither iPhones nor app
            builds. Free on the disk: 48 GB for Android, 90 to 125 GB for the iPhone.
          </Details>
          <Details title="I have Windows or Linux">They connect today, and earn nothing yet: their work is coming.</Details>
        </div>
      </Section>

      <section className="sec">
        <h2 className="h1">{closed ? "Come in." : "Begin."}</h2>
        <p className="lead" style={{ margin: "12px 0 24px" }}>
          {closed ? "We let people in a few at a time. A person reads what you leave, and we write to you." : "No password. A code comes by mail."}
        </p>
        <div className="row">
          {closed ? (
            <>
              <ButtonLink href={ask()}>Ask for an invitation</ButtonLink>
              <ButtonLink href={door()} look="line">
                Sign in
              </ButtonLink>
            </>
          ) : (
            <>
              <ButtonLink href={door(MY.phones)}>Open a phone</ButtonLink>
              <ButtonLink href={MY.newMac} look="line">
                Share my Mac
              </ButtonLink>
            </>
          )}
        </div>
      </section>
    </Outside>
  );
}
