import * as React from "react";

import { SIGNS } from "@/components/home/signs";
import { FIRST_MINUTES, GRID_DOLLARS, MINUTE_GRID, OWNER_PERCENT } from "@/content/products";
import { ButtonLink, Field, OsSign } from "@/design";
import { SERVICES, toYou, type Service, type ServiceKey } from "@/lib/services";
import { cn } from "@/lib/utils";
import { next } from "@/outside/next";
import { Picture } from "@/outside/pictures";

/** The first screen has them in the order of Home, with what runs first. Here what any computer can do comes first. */
const ORDER: readonly ServiceKey[] = ["computers", "models", "vpn", "phones", "builds"];
const FIVE = ORDER.map((key) => SERVICES.find((s) => s.key === key)!);

const CENTS = `${MINUTE_GRID} GRID, ${MINUTE_GRID * GRID_DOLLARS * 100} cents,`;
/** Only of what runs. */
const COSTS: Partial<Record<ServiceKey, string>> = {
  phones: `${CENTS} for each of the first ${FIRST_MINUTES} minutes of a day. Then nearly nothing.`,
  builds: `${CENTS} for each minute that it takes.`,
};

const One = ({ s }: { s: Service }) => {
  const Sign = SIGNS[s.key];
  const [does, which] = s.gives.map(toYou);
  const [word, href] = next(s);
  return (
    <section className={cn("sec ser", s.runs && "runs")} id={s.key}>
      <div className="t">
        <Sign />
        <h2 className="h1">{s.name}</h2>
        <p className="st">{s.today}</p>
      </div>
      <div className="both">
        <Field as="div" tone="sun" on className="gv">
          <Picture of={s.key} side="left" />
          <div className="tx">
            <p className="who">You share</p>
            <p className="big">{does}</p>
            <p>{which}</p>
            <p className="oss">
              {(["win", "linux", "mac"] as const).map((os) => (
                <OsSign key={os} os={os} className={s.on.includes(os) ? undefined : "not"} />
              ))}
            </p>
            <p>You get {s.runs ? `${OWNER_PERCENT}\u00a0%` : "a share"} of what they pay.</p>
          </div>
        </Field>
        <Field as="div" tone="night" on className="gt">
          <Picture of={s.key} side="right" />
          <div className="tx">
            <p className="who">You use</p>
            <p className="big">{toYou(s.use)}</p>
            {s.runs && COSTS[s.key] ? <p>{COSTS[s.key]}</p> : null}
            <ButtonLink look="line" small href={href} about={s.name}>
              {word}
            </ButtonLink>
          </div>
        </Field>
      </div>
    </section>
  );
};

/** The five services, each as large as the others: what one shares, what one gets, and a picture that lies over both. */
export const FiveServices = () => (
  <>
    {FIVE.map((s) => (
      <One key={s.key} s={s} />
    ))}
  </>
);
