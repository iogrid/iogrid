import * as React from "react";

import { EnterWord } from "@/components/enter-button";
import { Foot, TopLine, type TopLineProps } from "@/design";

/**
 * A page for whoever is not signed in: the line at the top, the page, the line at the bottom. It is always the deep blue
 * of the app (`dark` has these values), whatever somebody has chosen for his own pages.
 */
export const Outside = ({ children, ...top }: { children: React.ReactNode } & Pick<TopLineProps, "left" | "right">) => (
  <div className="io dark outside">
    <TopLine {...top} enter={<EnterWord />} />
    <main id="m">{children}</main>
    <Foot />
  </div>
);

/** The long texts: terms, privacy, and the pages that are not rebuilt yet. */
export const Words = ({ title, lead, children }: { title: string; lead?: React.ReactNode; children: React.ReactNode }) => (
  <Outside>
    <section className="head">
      <div className="in1">
        <h1>{title}</h1>
        {lead ? (
          <div className="lead" style={{ marginTop: 14 }}>
            {lead}
          </div>
        ) : null}
      </div>
    </section>
    <section className="sec" style={{ paddingTop: 0 }}>
      <div className="words">{children}</div>
    </section>
  </Outside>
);
