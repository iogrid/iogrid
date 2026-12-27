import type { Metadata, Route } from "next";
import Link from "next/link";
import { redirect } from "next/navigation";

import { SIGNS } from "@/components/home/signs";
import { TEST_MONEY } from "@/content/products";
import { Details, Field, OsSign, Row, Rows, Section } from "@/design";
import { isClosed } from "@/lib/closed";
import { ask } from "@/lib/door";
import { whoIsHere } from "@/lib/has-session";
import { START } from "@/lib/landing";
import { SERVICES } from "@/lib/services";
import { ComeIn } from "@/outside/come-in";
import { FirstLook } from "@/outside/first-look";
import { Outside } from "@/outside/frame";
import { FiveServices } from "@/outside/services";

const names = (runs: boolean) => SERVICES.filter((s) => s.runs === runs).map((s) => s.name).join(", ");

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

const COMPUTERS = (["win", "linux", "mac"] as const).map((os) => <OsSign key={os} os={os} />);

/**
 * The public page: what somebody can share and what he can use, as Home shows it, then each of the five services at the
 * same size, and what holds for all of them. What is said of one service alone stands on its own page.
 */
export default async function PublicPage() {
  if (await whoIsHere()) redirect(START as Route);
  const closed = isClosed();
  return (
    <Outside left="var(--public-left)" right="#fff">
      <FirstLook closed={closed} />
      <FiveServices />

      <section className="sec">
        <div className="two mid">
          <div>
            <h2 className="h1">Do both. It is one balance.</h2>
            <p className="lead" style={{ marginTop: 16 }}>
              What your computers earn pays for what you use. You see it on one page, and you never change sides.
            </p>
          </div>
          <div className="trio" role="img" aria-label="What your computers earn and what you use meet in one balance">
            <Field as="div" tone="sun" on>
              <span className="sg">{COMPUTERS}</span>
              <b>You share</b>
            </Field>
            <div className="c">
              <b className="num word">GRID</b>
              <span>one balance</span>
            </div>
            <Field as="div" tone="night" on>
              <span className="sg">
                {SERVICES.map(({ key }) => {
                  const Sign = SIGNS[key];
                  return <Sign key={key} />;
                })}
              </span>
              <b>You use</b>
            </Field>
          </div>
        </div>
      </section>

      <section className="sec">
        <div className="two">
          <div>
            <h2 className="h1">Your computer stays yours.</h2>
            <div className="yours">{COMPUTERS}</div>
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

      <Section title="Asked often">
        <div style={{ marginTop: 16 }}>
          {closed ? (
            <Details title="Who may come in?">
              Today people with an invitation. <Link href={ask() as Route}>Ask for yours</Link>: a person reads it, and we write to
              you.
            </Details>
          ) : null}
          <Details title="What is GRID?">
            The money inside ioGrid. 1 GRID stands for 0.08 dollars. {TEST_MONEY}
          </Details>
          <Details title="Which computers can earn today?">
            Macs with an Apple chip and 16 GB of memory. One with 8 GB runs Android phones, one at a time, and neither iPhones nor app
            builds. Free on the disk: 48 GB for Android, 90 to 125 GB for the iPhone. Windows and Linux connect today, and earn nothing
            yet: their work is coming.
          </Details>
        </div>
      </Section>

      <ComeIn closed={closed} />
    </Outside>
  );
}
