import * as React from "react";

import { OsSign, type Os } from "./os";

/** The small ones. */

/** What goes on by itself, in steps: a tick is done, the ring that turns is now, a dot is to come. Nothing here can be chosen, and it must not look so. */
export function Steps({ steps, now }: { steps: string[]; now: number }) {
  return (
    <ol className="steps">
      {steps.map((step, i) => (
        <li key={step} className={i < now ? "y" : i === now ? "z" : undefined} aria-current={i === now ? "step" : undefined}>
          <i aria-hidden="true" />
          {step}
          {i < now ? <span className="vh">, done</span> : null}
        </li>
      ))}
    </ol>
  );
}

/** How far it is, from 0 to 100, in the colour of the words around it. It moves where nobody knows how far. */
export const Progress = ({ label, value }: { label: string; value?: number }) =>
  value === undefined ? (
    <div className="pbar moves" role="progressbar" aria-label={label}>
      <i />
    </div>
  ) : (
    <div className="pbar" role="progressbar" aria-label={label} aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(value)}>
      <i style={{ width: `${Math.min(100, Math.max(0, value))}%` }} />
    </div>
  );

/** A question and its answer. The arrow points down, and up when it is open. */
export const Details = ({ title, open, children }: { title: React.ReactNode; open?: boolean; children: React.ReactNode }) => (
  <details open={open}>
    <summary>{title}</summary>
    <div>{children}</div>
  </details>
);

export const Tag = ({ children }: { children: React.ReactNode }) => <span className="tag">{children}</span>;

/** The first letter of a person. */
export const Face = ({ name }: { name: string }) => (
  <span className="face" aria-hidden="true">
    {initial(name)}
  </span>
);

export const initial = (name: string) => (Array.from(name.trim())[0] ?? "?").toUpperCase();

/** The sign of an app: its first letter, until its file tells its own sign. */
export const AppSign = ({ name, os }: { name: string; os?: Os }) => (
  <span className="aic" aria-hidden="true" style={{ color: "#0a1330", fontWeight: 700 }}>
    {initial(name)}
    {os ? <OsSign os={os} /> : null}
  </span>
);

/** Something to type or to copy as it stands. */
export const CodeLine = ({ children }: { children: React.ReactNode }) => <code className="codeb">{children}</code>;

/** An address to give away, with one button. */
export const LinkBox = ({ address, children }: { address: string; children: React.ReactNode }) => (
  <div className="linkbox">
    <span style={{ minWidth: 0, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>{address}</span>
    {children}
  </div>
);

/** How much of the whole. The number stands beside it in words. */
export const UseBar = ({ part }: { part: number }) => (
  <span className="use" aria-hidden="true">
    <i style={{ width: `${Math.min(100, Math.max(0, part * 100))}%` }} />
  </span>
);

export interface Fact {
  name: string;
  value: React.ReactNode;
}

/** A receipt: names at the left, values at the right. */
export const Receipt = ({ facts }: { facts: Fact[] }) => (
  <dl className="kv">
    {facts.map(({ name, value }) => (
      <div key={name}>
        <dt>{name}</dt>
        <dd>{value}</dd>
      </div>
    ))}
  </dl>
);
