/* From web/src/design/frame.tsx: the skip link, the head and the part of a page. Here the head is always the dark one. */

import * as React from "react";
import Link from "next/link";
import type { Route } from "next";

import { cn } from "@/lib/utils";

/** The first stop on every page for whoever moves with the keys. `to`: the id of its `main`. */
export const Skip = ({ to = "page" }: { to?: string }) => (
  <a className="btn skip" href={`#${to}`}>
    Skip to the page
  </a>
);

export interface HeadProps {
  /** The news of the page. */
  title: React.ReactNode;
  lead?: React.ReactNode;
  back?: { href: string; word: string };
  /** At the right, on a mobile below: the search, or a large number. */
  children?: React.ReactNode;
}

export const Head = ({ title, lead, back, children }: HeadProps) => (
  <section className="field ink head">
    <div className="in1 row between">
      <div>
        {back ? (
          <Link className="back" href={back.href as Route}>
            {back.word}
          </Link>
        ) : null}
        <h1 tabIndex={-1}>{title}</h1>
        {lead ? <p className="lead">{lead}</p> : null}
      </div>
      {children}
    </div>
  </section>
);

export interface SectionProps extends React.HTMLAttributes<HTMLElement> {
  title: string;
  /** One word at the right of its heading. */
  more?: React.ReactNode;
}

/** A part of a page, named by its heading. */
export function Section({ title, more, className, children, ...rest }: SectionProps) {
  const id = React.useId();
  return (
    <section className={cn("part", className)} aria-labelledby={id} {...rest}>
      {more ? (
        <div className="row between">
          <h2 id={id}>{title}</h2>
          {more}
        </div>
      ) : (
        <h2 id={id}>{title}</h2>
      )}
      {children}
    </section>
  );
}
