import * as React from "react";

import { cn } from "@/lib/utils";

/**
 * The signs that everybody knows: Windows, Linux, Apple and Android. They belong to others and only say what a computer
 * or a phone is: each has the shape of its owner's own drawing and is not changed. Where each comes from, its licence
 * and the sentence that it asks for: web/THIRD_PARTY.md, and /terms#signs for everybody.
 */
export type Os = "win" | "linux" | "mac" | "ios" | "android";

const WINDOWS = (
  <svg viewBox="0 0 4875 4875" aria-hidden="true" fill="currentColor">
    <path d="M0 0h2311v2310H0zm2564 0h2311v2311H2564zM0 2564h2311v2311H0zm2564 0h2311v2311H2564" />
  </svg>
);

const APPLE = (
  <svg viewBox="0 0 814 1000" aria-hidden="true" fill="currentColor">
    <path d="M788.1 340.9c-5.8 4.5-108.2 62.2-108.2 190.5 0 148.4 130.3 200.9 134.2 202.2-.6 3.2-20.7 71.9-68.7 141.9-42.8 61.6-87.5 123.1-155.5 123.1s-85.5-39.5-164-39.5c-76.5 0-103.7 40.8-165.9 40.8s-105.6-57-155.5-127C46.7 790.7 0 663 0 541.8c0-194.4 126.4-297.5 250.8-297.5 66.1 0 121.2 43.4 162.7 43.4 39.5 0 101.1-46 176.3-46 28.5 0 130.9 2.6 198.3 99.2zm-234-181.5c31.1-36.9 53.1-88.1 53.1-139.3 0-7.1-.6-14.3-1.9-20.1-50.6 1.9-110.8 33.7-147.1 75.8-28.5 32.4-55.1 83.6-55.1 135.5 0 7.8 1.3 15.6 1.9 18.1 3.2.6 8.4 1.3 13.6 1.3 45.4 0 102.5-30.4 135.5-71.3z" />
  </svg>
);

/** The robot of the published drawing. Its white lines are gaps here, so that it stands on every ground. */
const ROBOT = (
  <svg viewBox="-140 -63 280 331" aria-hidden="true" fill="currentColor">
    <path fillRule="evenodd" d="M-91 40.9a91 84 0 0 1 182 0zM-49.6 0a7.6 7.6 0 1 0 15.2 0 7.6 7.6 0 1 0-15.2 0zM34.4 0a7.6 7.6 0 1 0 15.2 0 7.6 7.6 0 1 0-15.2 0z" />
    <path d="M-91 48.1H91V180a22 22 0 0 1-22 22H-69a22 22 0 0 1-22-22z" />
    {[1, -1].map((side) => (
      <g key={side} transform={`scale(${side} 1)`}>
        <rect x="17.6" y="-82.4" width="5.8" height="78.8" rx="2.9" transform="rotate(29)" />
        <rect x="98.6" y="44.6" width="40.8" height="125.8" rx="20.4" />
        <rect x="13.6" y="141.6" width="40.8" height="125.8" rx="20.4" />
      </g>
    ))}
  </svg>
);

// eslint-disable-next-line @next/next/no-img-element -- a drawing of 50 KB that is on many pages: one file for all of them
const TUX = <img src="/signs/tux.svg" alt="" width={216} height={256} />;

const SIGN: Record<Os, React.ReactElement> = { win: WINDOWS, linux: TUX, mac: APPLE, ios: APPLE, android: ROBOT };

/** What a small mark on the sign can say. The sign itself never fades: one has to know it also when nothing runs. */
export type OsMark = "paused" | "silent";

const MARK: Record<OsMark, React.ReactElement> = {
  paused: <path d="M8.4 7v10M15.6 7v10" />,
  silent: <path d="M12 5.6v7.6M12 18.2v.01" />,
};

export const Mark = ({ says }: { says: OsMark }) => (
  <i>
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="4" strokeLinecap="round">
      {MARK[says]}
    </svg>
  </i>
);

export interface OsSignProps {
  os: Os;
  mark?: OsMark;
  className?: string;
}

/** One em high, and all of them look equally large. The words always stand beside or below it, so it is hidden from a screen reader. */
export const OsSign = ({ os, mark, className }: OsSignProps) => (
  <span className={cn("os", os, className)} aria-hidden="true">
    {SIGN[os]}
    {mark ? (
      <Mark says={mark} />
    ) : null}
  </span>
);

/** The same sign inside a drawing: in the middle of (x, y), so many units high. */
export const OsInside = ({ os, x, y, size }: { os: Os; x: number; y: number; size: number }) => {
  const box = { x: x - size / 2, y: y - size / 2, width: size, height: size };
  return os === "linux" ? <image href="/signs/tux.svg" {...box} /> : React.cloneElement(SIGN[os] as React.ReactElement<React.SVGProps<SVGSVGElement>>, box);
};
