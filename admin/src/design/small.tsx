/* The two marks and the logo of web/src/design/marks.tsx, and from its small.tsx and rows.tsx what this app uses. */

import * as React from "react";

import { cn } from "@/lib/utils";

/** A bar: it came in, it is done. A word always stands beside it. */
export const In = () => <i className="i" aria-hidden="true" />;
/** A ring: it went out, it waits. */
export const Out = () => <i className="o" aria-hidden="true" />;

/** ioGrid as one drawing: a power sign is its "io", and the bar is green because it is on. Whoever hears the page needs the word beside it. */
export const Logo = () => (
  <svg viewBox="0 0 305.64 91.09" fill="currentColor" aria-hidden="true">
    <path d="M0 50.92C0 33.27 11.49 18.31 27.4 13.1V28.4C19.46 32.77 14.08 41.22 14.08 50.92C14.08 65.11 25.59 76.62 39.78 76.62C53.97 76.62 65.48 65.11 65.48 50.92C65.48 41.22 60.1 32.77 52.16 28.4V13.1C68.07 18.31 79.56 33.27 79.56 50.92C79.56 72.89 61.75 90.7 39.78 90.7C17.81 90.7 0 72.89 0 50.92ZM130.51 91.09C124.96 91.09 119.75 90.06 114.89 88C110.02 85.94 105.77 83.07 102.13 79.4C98.49 75.73 95.64 71.46 93.58 66.59C91.51 61.71 90.48 56.46 90.48 50.84C90.48 45.19 91.53 39.94 93.62 35.1C95.72 30.25 98.62 26 102.32 22.34C106.03 18.68 110.37 15.83 115.35 13.8C120.32 11.76 125.68 10.75 131.42 10.75C137.89 10.75 143.82 11.95 149.22 14.36C154.62 16.76 159.11 20.14 162.68 24.48L152.29 34.87C149.87 31.64 146.87 29.18 143.27 27.49C139.66 25.8 135.69 24.96 131.33 24.96C126.4 24.96 122.03 26.04 118.23 28.21C114.44 30.38 111.48 33.4 109.35 37.27C107.22 41.15 106.16 45.66 106.16 50.81C106.16 55.95 107.22 60.48 109.33 64.4C111.44 68.31 114.32 71.37 117.96 73.57C121.6 75.77 125.76 76.88 130.44 76.88C135.29 76.88 139.44 75.98 142.9 74.18C146.36 72.39 149.01 69.74 150.86 66.24C151.81 64.43 152.52 62.4 152.98 60.17H129.45V46.63H169.32V48.84C169.32 58.14 167.65 65.93 164.32 72.21C160.99 78.49 156.41 83.2 150.59 86.36C144.76 89.51 138.07 91.09 130.51 91.09ZM179.22 89.92V36.32H194.04V41.04C194.08 40.99 194.12 40.94 194.16 40.9C197.36 37.1 201.93 35.21 207.87 35.21C210.49 35.21 212.83 35.64 214.88 36.5C216.93 37.36 218.78 38.72 220.43 40.58L211.28 51.28C210.44 50.37 209.46 49.7 208.32 49.26C207.19 48.83 205.88 48.61 204.39 48.61C201.32 48.61 198.82 49.57 196.91 51.49C194.99 53.4 194.04 56.35 194.04 60.34V89.92ZM225.51 89.92V36.32H240.34V89.92ZM224.58 19.49C224.58 14.88 228.31 11.14 232.92 11.14C237.53 11.14 241.27 14.88 241.27 19.49C241.27 24.1 237.53 27.84 232.92 27.84C228.31 27.84 224.58 24.1 224.58 19.49ZM275.74 91.03C270.77 91.03 266.32 89.81 262.4 87.37C258.49 84.93 255.4 81.61 253.14 77.41C250.88 73.21 249.75 68.47 249.75 63.18C249.75 57.84 250.88 53.07 253.13 48.87C255.39 44.68 258.47 41.35 262.38 38.89C266.3 36.44 270.75 35.21 275.74 35.21C279.58 35.21 283.04 35.99 286.11 37.54C287.87 38.43 289.44 39.52 290.82 40.8V0H305.64V89.92H290.97V85.18C289.58 86.53 287.97 87.68 286.15 88.62C283.05 90.22 279.58 91.03 275.74 91.03ZM278.28 77.42C280.99 77.42 283.34 76.81 285.33 75.6C287.33 74.38 288.89 72.7 290.02 70.56C291.15 68.41 291.72 65.93 291.72 63.12C291.72 60.28 291.16 57.8 290.03 55.67C288.9 53.54 287.34 51.87 285.34 50.65C283.34 49.43 281.01 48.82 278.35 48.82C275.69 48.82 273.36 49.43 271.35 50.65C269.35 51.88 267.76 53.57 266.59 55.71C265.43 57.86 264.85 60.33 264.85 63.12C264.85 65.91 265.42 68.38 266.57 70.54C267.71 72.69 269.31 74.38 271.35 75.59C273.38 76.81 275.7 77.42 278.28 77.42Z" />
    <path fill="#17B26A" d="M32.37 56.49V0H47.19V56.49Z" />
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

/** What did not work, or could not be looked at. */
export const Trouble = ({ children }: { children: React.ReactNode }) => (
  <p className="field bad trouble" role="alert">
    {children}
  </p>
);
