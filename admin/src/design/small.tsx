/* The two marks and the logo of web/src/design/marks.tsx, and from its small.tsx and rows.tsx what this app uses. */

import * as React from "react";

import { cn } from "@/lib/utils";

/** A bar: it came in, it is done. A word always stands beside it. */
export const In = () => <i className="i" aria-hidden="true" />;
/** A ring: it went out, it waits. */
export const Out = () => <i className="o" aria-hidden="true" />;

export const Logo = () => (
  <svg viewBox="0 0 31 23" fill="none" aria-hidden="true">
    <circle cx="3.5" cy="3.5" r="3.5" fill="currentColor" />
    <rect y="8.5" width="7" height="14.5" rx="3.5" fill="currentColor" />
    <circle cx="20" cy="14" r="6" stroke="currentColor" strokeWidth="6" />
  </svg>
);

/** The first letter of a person. */
export const initial = (name: string) => (Array.from(name.trim())[0] ?? "?").toUpperCase();

/** How far it is, from 0 to 100, in the colour of the words around it. */
export const Progress = ({ label, value }: { label: string; value: number }) => (
  <div className="pbar" role="progressbar" aria-label={label} aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(value)}>
    <i style={{ width: `${Math.min(100, Math.max(0, value))}%` }} />
  </div>
);

/** A question and its answer. Closed it has a ring, open a bar. */
export const Details = ({ title, open, children }: { title: React.ReactNode; open?: boolean; children: React.ReactNode }) => (
  <details open={open}>
    <summary>{title}</summary>
    <div>{children}</div>
  </details>
);

export interface Fact {
  name: string;
  value: React.ReactNode;
  /** It is what is wrong, or what speaks against it. */
  bad?: boolean;
}

/** Names at the left, values at the right. What is not known is left out. */
export const Facts = ({ facts, className }: { facts: (Fact | false | null | undefined)[]; className?: string }) => (
  <dl className={cn("kv fx", className)}>
    {facts.map((fact) =>
      fact ? (
        <div key={fact.name}>
          <dt>{fact.name}</dt>
          <dd style={fact.bad ? { color: "var(--bad)" } : undefined}>{fact.value}</dd>
        </div>
      ) : null,
    )}
  </dl>
);

/** A list: two lines, one thing at the right. */
export const Rows = ({ label, className, children }: { label?: string; className?: string; children: React.ReactNode }) => (
  <ul className={cn("list", className)} aria-label={label}>
    {children}
  </ul>
);

export interface RowProps {
  title: React.ReactNode;
  more?: React.ReactNode;
  /** At the right: a button, an amount. */
  children?: React.ReactNode;
}

export const Row = ({ title, more, children }: RowProps) => (
  <li className="stk1">
    <div className="w">
      <b>{title}</b>
      {more ? <span>{more}</span> : null}
    </div>
    {children}
  </li>
);

/** What somebody has just done, in the place where it could be done. */
export const Done = ({ children }: { children: React.ReactNode }) => (
  <p className="key done" role="status">
    <In />
    <b>{children}</b>
  </p>
);

/** What did not work, or could not be looked at. */
export const Trouble = ({ children }: { children: React.ReactNode }) => (
  <p className="field bad trouble" role="alert">
    {children}
  </p>
);
