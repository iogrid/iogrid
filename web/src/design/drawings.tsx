import * as React from "react";

import { cn } from "@/lib/utils";

/** The drawings: things, never scenes. All are hidden from who listens to the page, for a word stands beside each. */

/** The home with a light in it: the VPN. */
export const HomeDrawing = ({ large }: { large?: boolean }) => (
  <svg className={cn("vpnh", large && "lg")} viewBox="0 0 120 112" fill="none" stroke="currentColor" aria-hidden="true">
    <path d="M10 52L60 10l50 42" strokeWidth="7" strokeLinecap="round" strokeLinejoin="round" />
    <path d="M22 46v56h76V46" strokeWidth="7" strokeLinejoin="round" />
    <circle cx="60" cy="72" r="13" strokeWidth="9" />
  </svg>
);

/** The way of one service, from who gives to who gets. `on`: something goes along it now. `soon`: nobody can use it yet. */
export const Wire = ({ on, soon }: { on?: boolean; soon?: boolean }) => (
  <span className={cn("wire", on && "on", soon && "soon")} aria-hidden="true">
    <i />
  </span>
);

/**
 * The line between a side and the balance. `on`: it moves, and the mark says which way. Dashed when nothing runs.
 */
export function Flow({ kind, on, down }: { kind: "i" | "o"; on: boolean; down?: boolean }) {
  const at = `calc(${kind === "i" ? 38 : 44}% - 10px)`;
  return (
    <div className={cn("flow", down && "v", !on && "off")} aria-hidden="true">
      {on ? (
        <span className="bit" style={down ? { top: at } : { left: at }}>
          <i className={kind} />
        </span>
      ) : null}
    </div>
  );
}
