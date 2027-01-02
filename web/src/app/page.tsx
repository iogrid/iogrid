import type { Metadata, Route } from "next";
import Link from "next/link";
import { redirect } from "next/navigation";

import { KINDS } from "@/components/home/kinds";
import { GRID_DOLLARS, OWNER_PERCENT, ownerDay, TEST_MONEY } from "@/content/products";
import { ButtonLink, Details, Device, Row, Rows, Section } from "@/design";
import { isClosed } from "@/lib/closed";
import { ask, door, MY } from "@/lib/door";
import { whoIsHere } from "@/lib/has-session";
import { apiUrl } from "@/lib/hosts";
import { START } from "@/lib/landing";
import { Cards } from "@/outside/cards";
import { ComeIn } from "@/outside/come-in";
import { FIVE } from "@/outside/five";
import { Outside } from "@/outside/frame";
import { PHONE_PAGE, SHOWN } from "@/outside/shown";
import { Globe, HowMany, LivePlaces } from "@/outside/world/world";

const names = (runs: boolean) => FIVE.filter((s) => s.runs === runs).map((s) => s.name).join(", ");

export const metadata: Metadata = {
  title: { absolute: "ioGrid: share your computer, use what others share" },
  description: [
    "One network of people’s own computers, with Windows, Linux and Mac.",
    names(true) && `Today, by invitation: ${names(true)}.`,
    names(false) && `Coming: ${names(false)}.`,
    TEST_MONEY,
  ]
    .filter(Boolean)
    .join(" "),
};

/** The public page: the network as it is at this moment, what one can use, and what one's own computer earns. */
export default async function PublicPage() {
  if (await whoIsHere()) redirect(START as Route);
  const closed = isClosed();
  return (
    <Outside>
      <LivePlaces api={apiUrl()}>
        <section className="hero">
          <Globe />
          <div className="words1">
            <h1>Everyone’s computers, one network.</h1>
            <p className="lead">
              Use an Android in your browser, and an iPhone later. Turn your code into a finished app, or go online from another
              country. Share your own computer, and what it earns pays for what you use.
            </p>
            <div className="row">
              <ButtonLink className="go" href={closed ? ask() : door(MY.phones)}>
                {closed ? "Ask for an invitation" : "Open a phone"}
              </ButtonLink>
              <ButtonLink look="line" href={`${PHONE_PAGE}#${SHOWN}`}>
                Watch a phone open
              </ButtonLink>
            </div>
            <p className="soft small">
              {closed ? (
                <>
                  By invitation today, with test money. <Link href={door() as Route}>Invited? Sign in</Link>
                </>
              ) : (
                "With test money today."
              )}
            </p>
            <HowMany />
          </div>
        </section>

        <section className="sec" id="use">
          <h2 className="h1">What you can use.</h2>
          <Cards />
        </section>
      </LivePlaces>

      <section className="earn" id="share" aria-label="Share your computer">
        <div className="in1 two mid">
          <div>
            <h2 className="h1">Your computer can earn.</h2>
            <p className="lead">
              While you do something else, it opens phones and builds apps for others. {OWNER_PERCENT}&nbsp;% of what they spend on it
              is yours, and it pays for what you use here.
            </p>
            <ul className="comps1" aria-label="Computers you can share">
              {KINDS.map(({ system, name, says }) => (
                <li key={name}>
                  <Device os={system} />
                  <span>
                    <b>{name}</b> <small>{says}</small>
                  </span>
                </li>
              ))}
            </ul>
            <div className="row">
              <ButtonLink href={closed ? ask("mac") : MY.newMac} about={closed ? "with my computer" : undefined}>
                {closed ? "Ask for an invitation" : "Share a computer"}
              </ButtonLink>
              <ButtonLink look="line" href="/providers">
                How it works
              </ButtonLink>
            </div>
          </div>
          <div className="brings">
            <p>A phone that somebody has open for one hour a day brings you</p>
            <p className="num">{ownerDay(60)}</p>
            <p>
              <b>GRID a day.</b> 1 GRID stands for {GRID_DOLLARS} dollars. {TEST_MONEY}
            </p>
          </div>
        </div>
      </section>

      <section className="sec">
        <div className="two">
          <h2 className="h1">Your computer stays yours.</h2>
          <Rows>
            <Row title="You choose what runs on it" more="We look at each piece of work before it runs, and what you do not switch on never runs." />
            <Row title="You can pause it" more="From any device, whenever you like. It takes no work when its disk is nearly full." />
            <Row title="You see all of it" more="What kind of work, how long, how much data, what it earned." />
          </Rows>
        </div>
      </section>

      <Section title="Asked often">
        <div style={{ marginTop: 16 }}>
          {closed ? (
            <Details title="Who may come in?">
              Today people with an invitation. <Link href={ask() as Route}>Ask for yours</Link>: a person reads it, and we write to
              you.
            </Details>
          ) : null}
          <Details title="What is GRID?">
            The money inside ioGrid. 1 GRID stands for {GRID_DOLLARS} dollars. {TEST_MONEY}
          </Details>
          <Details title="Which computers can earn today?">
            Macs with an Apple chip and 16 GB of memory. One with 8 GB runs Android phones, one at a time, and neither iPhones nor app
            builds. Free on the disk: 45 GB for Android, 90 to 125 GB for the iPhone. Windows and Linux connect today, and earn nothing
            yet: their work is coming.
          </Details>
        </div>
      </Section>

      <ComeIn closed={closed} />
    </Outside>
  );
}
