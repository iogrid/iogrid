import type { Metadata, Route } from "next";
import Link from "next/link";
import { redirect } from "next/navigation";

import { OWNER_PERCENT, TEST_MONEY } from "@/content/products";
import { count, howMany, LINE_IS_YOURS, SERVICES } from "@/content/services";
import { ButtonLink, Details, Field, MacDrawing, Row, Rows, Section } from "@/design";
import { auth } from "@/lib/auth";
import { isClosed } from "@/lib/closed";
import { ask, door, MY } from "@/lib/door";
import { hasSession } from "@/lib/has-session";
import { START } from "@/lib/landing";
import { Outside } from "@/outside/frame";
import { FirstScreen, ServiceCards } from "@/outside/network";
import { WhatWorksToday } from "@/outside/sections";
import { SmallPhone } from "@/outside/watch";

export const metadata: Metadata = {
  title: { absolute: "ioGrid: use other people’s computers, and share yours" },
  description:
    "One network of people’s own computers. By invitation today, on Macs: phones in your browser and app builds. Computers, AI models and a VPN are coming. Test money today.",
};

/**
 * The public page: what one can share, what one can use, and how far each of it is, in the first minute. While ioGrid is
 * closed, a way in asks for an invitation, for every other one would end at a shut door.
 */
export default async function PublicPage() {
  if ((await hasSession()) && (await auth())?.user) redirect(START as Route);
  const closed = isClosed();
  const [today, coming] = howMany();
  return (
    <Outside left="var(--first-left)" right="var(--first-right)">
      <FirstScreen
        share={<ButtonLink href={MY.newMac}>Share my computer</ButtonLink>}
        use={<ButtonLink href="/use">See all {count(SERVICES.length).toLowerCase()}</ButtonLink>}
      />

      <section className="sec" id="use">
        <h2 className="h1">{count(SERVICES.length)} things to use.</h2>
        <p className="lead" style={{ marginTop: 14 }}>
          Each of them runs on somebody’s own computer. {today} {coming}
        </p>
        <ServiceCards />
      </section>

      <section className="sec" id="share">
        <div className="two">
          <div>
            <h2 className="h1">One switch to share.</h2>
            <p className="lead" style={{ marginTop: 14 }}>
              You do not choose between {count(SERVICES.length).toLowerCase()} things. You share the computer, and ioGrid brings it the work that it can do.
            </p>
            <div style={{ marginTop: 26 }}>
              <ButtonLink href={MY.newMac} look="line">
                What my computer can do
              </ButtonLink>
            </div>
          </div>
          <Rows>
            <Row title="A Mac" more={`Earns today, with phones and app builds, by invitation. You get ${OWNER_PERCENT}\u00a0% of what they pay.`} />
            <Row title="Windows and Linux" more="Coming: other people’s programs, in a locked part of the computer. Today you can connect it, and it earns nothing yet." />
            <Row title="Power for AI" more="Not open yet: AI models that answer on people’s graphics cards." />
            <Row title="Your internet line" more={`Coming, and never by itself: it asks for a yes of its own. ${LINE_IS_YOURS}`} />
          </Rows>
        </div>
      </section>

      <section className="sec">
        <div className="two mid">
          <div>
            <h2 className="h1">Do both. It is one balance.</h2>
            <p className="lead" style={{ marginTop: 16 }}>
              What your Mac earns opens your phones. You see it on one page, and you never change sides.
            </p>
          </div>
          <div className="trio" role="img" aria-label="What the Mac earns and what the phone costs meet in one balance">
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

      <section className="sec">
        <div className="two">
          <div>
            <h2 className="h1">Your computer stays yours.</h2>
            <div style={{ marginTop: 30, color: "var(--i)" }}>
              <MacDrawing look="studio" width={210} lit />
            </div>
          </div>
          <Rows>
            <Row title="It is locked away from the rest" more="Each phone and each build of others runs in a computer of its own inside your Mac, which is deleted afterwards." />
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
          <Details title="What is GRID?">The money inside ioGrid. 1 GRID stands for 0.08 dollars. {TEST_MONEY}</Details>
          <Details title="Which computers can earn today?">
            Macs with an Apple chip and 16 GB of memory. One with 8 GB runs Android phones, one at a time, and neither iPhones nor app
            builds. Free on the disk: 48 GB for Android, 90 to 125 GB for the iPhone. Windows and Linux computers cannot earn yet.
          </Details>
          <Details title="Can the owner of a computer look into what runs there?">
            We look at each Mac before others may use it. Still, it is somebody’s computer: someone who tries hard could look in. Use no
            passwords there that matter elsewhere.
          </Details>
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
              <ButtonLink href={door()}>Sign in</ButtonLink>
              <ButtonLink href={MY.newMac} look="line">
                Share my computer
              </ButtonLink>
            </>
          )}
        </div>
      </section>
    </Outside>
  );
}
