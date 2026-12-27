import Link from "next/link";
import type { Route } from "next";

import { MARKS, SERVICES } from "@/content/services";
import { Row, Rows, Section, SERVICE_SIGNS } from "@/design";

/** The five services for whoever is signed in: each with how far it is, and the way to it. */
export const MyServices = () => (
  <Section title="What you can use">
    <Rows label="What you can use">
      {SERVICES.map((s) => {
        const Sign = SERVICE_SIGNS[s.key];
        return (
          <Row
            key={s.key}
            picture={
              <span className="ssign">
                <Sign />
              </span>
            }
            title={
              <span className="named">
                <Link href={s.mine as Route}>{s.name}</Link> <span className={`wd ${s.mark}`}>{MARKS[s.mark]}</span>
              </span>
            }
            more={s.use}
          />
        );
      })}
    </Rows>
  </Section>
);
