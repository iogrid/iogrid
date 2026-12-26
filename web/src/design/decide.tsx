import * as React from "react";

import { short, width } from "./amount";

/**
 * Where one thing is decided. On a phone it stands fixed at the lower edge, with what somebody has and
 * what it comes to above its one button; the page's `main` has the class `has-decide` then.
 */
export function Decide({ has, then, children }: { has?: React.ReactNode; then?: React.ReactNode; children: React.ReactNode }) {
  return (
    <div className="decide">
      {has || then ? (
        <p className="dl">
          <span>{has}</span>
          <span>{then}</span>
        </p>
      ) : null}
      {children}
    </div>
  );
}

/** A number as large as its place allows. */
export function Fit({ nano, text, ...rest }: { nano: bigint; text?: string } & React.HTMLAttributes<HTMLSpanElement>) {
  return (
    <span {...rest} className="num fit" style={{ "--w": width(nano) } as React.CSSProperties}>
      {text ?? short(nano)}
    </span>
  );
}
