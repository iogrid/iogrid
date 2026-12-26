import * as React from "react";

/**
 * The one button of a page where one thing is decided, with a line above it: what he has, what it costs. On a
 * mobile it stands at the bottom, always in sight, and takes the place of the bar and the foot (phones.css).
 * The page's `main` has `has-decide` for the room it needs. At most one on a page.
 */
export const Decide = ({ line, children }: { line?: React.ReactNode; children: React.ReactNode }) => (
  <div className="decide">
    {line ? <p className="dl">{line}</p> : null}
    {children}
  </div>
);
