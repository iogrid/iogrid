import Link from "next/link";
import type { Route } from "next";

import { KINDS } from "@/components/home/kinds";
import { SIGNS } from "@/components/home/signs";
import { ButtonLink, Field, MacDrawing, Phone, PhoneCard, Shelf, tone, Wire } from "@/design";
import { ask, door, MY } from "@/lib/door";
import { cn } from "@/lib/utils";
import { COMING, SERVICES, toYou, type Service } from "@/lib/services";
import { SHOWN } from "@/outside/shown";

/** One step for each: what runs is shown, what is coming can be asked for. */
const next = (s: Service): [word: string, href: string] =>
  s.key === "phones" ? ["See one open", `#${SHOWN}`] : s.runs ? ["What it costs", "/prices"] : ["Tell me when", s.page];

/**
 * The first look of a stranger, built as Home is: at the left the computers that somebody can share, at the right
 * what he can use, and the five services as lines from one to the other.
 */
export const FirstLook = ({ closed }: { closed: boolean }) => (
  <div className="stage home five front">
    <div className={cn(tone("sun", true), "half")} />
    <div className={cn(tone("night", true), "half r")} />
    <div className="plate plbg" />
    <Field tone="sun" on className="in fresh" aria-label="Share your computer">
      <p className="which">
        <b>You share</b> and earn
      </p>
      <h2>Share your computer.</h2>
      <ul className="comps" aria-label="Computers you can share">
        {KINDS.map(({ look, name, says, width, earns }) => (
          <li key={name}>
            <div className="c">
              <span className="pic">
                <MacDrawing look={look} width={width} lit={earns} />
              </span>
              <b>{name}</b> <small>{says}</small>
            </div>
          </li>
        ))}
      </ul>
      <div className="says">
        <p className="what">A Mac earns with an Apple chip, from 8 GB on.</p>
        <ButtonLink small href={closed ? ask("mac") : MY.newMac} about={closed ? "with my computer" : undefined}>
          {closed ? "Ask for an invitation" : "Add a computer"}
        </ButtonLink>
      </div>
    </Field>
    <section className="plate" aria-label="ioGrid">
      <h1>One network of people’s own computers.</h1>
      <p className="lead">What yours earns pays for what you use.</p>
      <p className="inv">
        {closed ? (
          <>
            For invited people today, with test money. <Link href={door() as Route}>Invited? Sign in</Link>
          </>
        ) : (
          "With test money today."
        )}
      </p>
    </section>
    <Field tone="night" on className="out fresh" aria-label="Use what others share">
      <p className="which">
        <b>You use</b> and pay
      </p>
      <h2>Use what others share.</h2>
      <Shelf label="Phones you can open">
        {([["ios", "iPhone"], ["android", "Android"]] as const).map(([kind, name]) => (
          <PhoneCard
            key={kind}
            name={name}
            says="in your browser"
            picture={<Phone kind={kind} size={1.45} state="open" apps={["Shop", "Notes"]} />}
          />
        ))}
      </Shelf>
      <div className="says">
        <p className="what">A phone is the first thing to try.</p>
        <ButtonLink small href={closed ? ask("phone") : door(MY.phones)} about={closed ? "with a phone" : undefined}>
          {closed ? "Ask for an invitation" : "Open a phone"}
        </ButtonLink>
      </div>
    </Field>
    <ul className="svcs" aria-label="The five services">
      {SERVICES.map((s) => {
        const Sign = SIGNS[s.key];
        const [does, which] = s.gives.map(toYou);
        const [word, href] = next(s);
        return (
          <li key={s.key} className={cn(s.runs && "runs")}>
            <div className={cn(tone("sun", true), "side gv")}>
              <Sign />
              <span className="tx">
                <b>{does}</b> <small>{which}</small>
              </span>
              <Wire soon={!s.runs} />
            </div>
            <div className="mid">
              <Sign />
              <span>
                <b>{s.name}</b> {s.runs ? null : <em>{COMING}</em>} <small>{toYou(s.use)}</small>
              </span>
            </div>
            <div className={cn(tone("night", true), "side gt")}>
              <Wire soon={!s.runs} />
              <ButtonLink look="word" href={href} about={s.name}>
                {word}
              </ButtonLink>
            </div>
          </li>
        );
      })}
    </ul>
  </div>
);
