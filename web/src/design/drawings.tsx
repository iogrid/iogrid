import * as React from "react";

import { cn } from "@/lib/utils";

/** The drawings: things, never scenes. All are hidden from who listens to the page, for a word stands beside each. */

export type MacLook = "mini" | "studio" | "book" | "imac";

const MARK = ({ x, y, by }: { x: number; y: number; by: number }) => (
  <g className="mk" transform={`translate(${x} ${y}) scale(${by})`}>
    <circle cx="3.5" cy="3.5" r="3.5" fill="currentColor" />
    <rect y="8.5" width="7" height="14.5" rx="3.5" fill="currentColor" />
    <circle cx="20" cy="14" r="6" stroke="currentColor" strokeWidth="6" fill="none" />
  </g>
);
const Ports = ({ x, y }: { x: number; y: number }) => (
  <>
    <rect className="dk" x={x} y={y} width="17" height="6.5" rx="3.25" />
    <rect className="dk" x={x + 27} y={y} width="17" height="6.5" rx="3.25" />
  </>
);

const MACS: Record<MacLook, { box: string; drawing: React.ReactNode }> = {
  mini: {
    box: "0 0 240 108",
    drawing: (
      <>
        <rect className="sh" x="14" y="101" width="212" height="7" rx="3.5" />
        <rect className="dk" x="34" y="92" width="172" height="11" rx="4" />
        <rect className="al2 bd" x="6" y="6" width="228" height="88" rx="13" />
        <path className="al3" d="M6 19A13 13 0 0 1 19 6h8v88h-8A13 13 0 0 1 6 81zM234 19a13 13 0 0 0-13-13h-8v88h8a13 13 0 0 0 13-13z" />
        <path className="al1" d="M19 6h202a13 13 0 0 1 12.2 8.5H6.8A13 13 0 0 1 19 6z" />
        <Ports x={46} y={57} />
        <circle className="dk" cx="170" cy="60" r="4" />
        <circle className="lamp" cx="194" cy="60" r="4.5" />
      </>
    ),
  },
  studio: {
    box: "0 0 240 134",
    drawing: (
      <>
        <rect className="sh" x="14" y="127" width="212" height="7" rx="3.5" />
        <rect className="dk" x="34" y="118" width="172" height="11" rx="4" />
        <rect className="al2 bd" x="6" y="4" width="228" height="116" rx="13" />
        <path className="al3" d="M6 17A13 13 0 0 1 19 4h8v116h-8a13 13 0 0 1-13-13zM234 17a13 13 0 0 0-13-13h-8v116h8a13 13 0 0 0 13-13z" />
        <path className="al1" d="M19 4h202a13 13 0 0 1 12.2 8.5H6.8A13 13 0 0 1 19 4z" />
        <Ports x={42} y={86} />
        <rect className="dk" x="112" y="87" width="46" height="4.5" rx="2.25" />
        <circle className="lamp" cx="194" cy="89" r="4.5" />
      </>
    ),
  },
  book: {
    box: "0 0 240 146",
    drawing: (
      <>
        <rect className="sh" x="4" y="140" width="232" height="6" rx="3" />
        <rect className="dk bd" x="32" y="4" width="176" height="122" rx="10" />
        <rect className="gl" x="39" y="11" width="162" height="108" rx="4" />
        <MARK x={100} y={50} by={1.3} />
        <path className="al2 bd" d="M4 126h232v4a11 11 0 0 1-11 11H15a11 11 0 0 1-11-11z" />
        <path className="al1" d="M4 126h232v3.5H4z" />
        <path className="al3" d="M97 126h46a5 5 0 0 1-5 5h-36a5 5 0 0 1-5-5z" />
      </>
    ),
  },
  imac: {
    box: "0 0 240 196",
    drawing: (
      <>
        <rect className="sh" x="60" y="189" width="120" height="7" rx="3.5" />
        <path className="al3" d="M92 156h56l7 34H85z" />
        <rect className="al2" x="80" y="186" width="80" height="6" rx="3" />
        <rect className="al2 bd" x="10" y="4" width="220" height="154" rx="12" />
        <rect className="gl" x="19" y="13" width="202" height="114" rx="3" />
        <MARK x={100} y={56} by={1.3} />
      </>
    ),
  },
};

export interface MacDrawingProps {
  look?: MacLook;
  width: number;
  /** Its lamp is lit: it earns now. */
  lit?: boolean;
  /** Only its outline: there is no sign from it. */
  gone?: boolean;
  className?: string;
}

export function MacDrawing({ look = "mini", width, lit, gone, className }: MacDrawingProps) {
  const { box, drawing } = MACS[look];
  return (
    <svg className={cn("mac", lit && "lit", gone && "gone", className)} viewBox={box} width={width} aria-hidden="true">
      {drawing}
    </svg>
  );
}

/** The home with a light in it: the VPN. */
export const HomeDrawing = ({ large }: { large?: boolean }) => (
  <svg className={cn("vpnh", large && "lg")} viewBox="0 0 120 112" fill="none" stroke="currentColor" aria-hidden="true">
    <path d="M10 52L60 10l50 42" strokeWidth="7" strokeLinecap="round" strokeLinejoin="round" />
    <path d="M22 46v56h76V46" strokeWidth="7" strokeLinejoin="round" />
    <circle cx="60" cy="72" r="13" strokeWidth="9" />
  </svg>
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
