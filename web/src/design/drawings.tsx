import * as React from "react";

import { cn } from "@/lib/utils";

/** The drawings: things, never scenes. All are hidden from who listens to the page, for a word stands beside each. */

export type MacLook = "mini" | "studio" | "book" | "imac";
/** A computer that is no Mac: with Windows it is a gaming PC, with Linux a screen and its box. Drawings of our own, never a mark of theirs. */
export type ComputerLook = MacLook | "tower" | "linux";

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

const MACS: Record<ComputerLook, { box: string; drawing: React.ReactNode }> = {
  tower: {
    box: "0 0 160 180",
    drawing: (
      <>
        <rect className="sh" x="12" y="173" width="136" height="7" rx="3.5" />
        <rect className="dk" x="20" y="164" width="24" height="11" rx="3" />
        <rect className="dk" x="116" y="164" width="24" height="11" rx="3" />
        <rect className="bd" x="5" y="4" width="150" height="164" rx="13" fill="#24343A" />
        <rect className="gl" x="13" y="12" width="90" height="148" rx="7" />
        <rect x="23" y="22" width="70" height="72" rx="5" fill="#7FA4AC" opacity=".22" />
        <circle className="dk" cx="49" cy="55" r="20" />
        <circle className="mk" cx="49" cy="55" r="14.5" fill="none" stroke="currentColor" strokeWidth="4.5" />
        <path d="M78 36v38M86 36v38" stroke="#7FA4AC" strokeWidth="4.5" strokeLinecap="round" />
        <rect className="al2" x="13" y="103" width="84" height="23" rx="4" />
        <rect className="al1" x="13" y="103" width="84" height="6" rx="3" />
        <rect className="dk" x="22" y="113" width="60" height="7" rx="3.5" />
        <path className="mk" d="M26 116.5h34" stroke="currentColor" strokeWidth="4" strokeLinecap="round" />
        <path className="dk" d="M13 138h90v15a7 7 0 0 1-7 7H20a7 7 0 0 1-7-7z" />
        <path d="M24 149h22" stroke="#4F656B" strokeWidth="4" strokeLinecap="round" />
        <circle className="dk" cx="129" cy="33" r="19.5" />
        <circle className="mk" cx="129" cy="33" r="14.5" fill="none" stroke="currentColor" strokeWidth="5.5" />
        <circle cx="129" cy="33" r="4.5" fill="#7FA4AC" />
        <circle className="dk" cx="129" cy="78" r="19.5" />
        <circle className="mk" cx="129" cy="78" r="14.5" fill="none" stroke="currentColor" strokeWidth="5.5" />
        <circle cx="129" cy="78" r="4.5" fill="#7FA4AC" />
        <circle className="dk" cx="129" cy="123" r="19.5" />
        <circle className="mk" cx="129" cy="123" r="14.5" fill="none" stroke="currentColor" strokeWidth="5.5" />
        <circle cx="129" cy="123" r="4.5" fill="#7FA4AC" />
        <circle className="lamp" cx="129" cy="154" r="4" />
      </>
    ),
  },
  linux: {
    box: "0 0 240 172",
    drawing: (
      <>
        <rect className="sh" x="46" y="165" width="190" height="7" rx="3.5" />
        <rect className="dk" x="92" y="136" width="20" height="26" />
        <rect className="dk" x="62" y="157" width="80" height="9" rx="4.5" />
        <rect className="dk bd" x="6" y="6" width="192" height="134" rx="12" />
        <rect className="gl" x="14" y="14" width="176" height="118" rx="6" />
        <g fill="none" strokeWidth="8" strokeLinecap="round" strokeLinejoin="round">
        <path className="mk" d="M36 40l16 14-16 14" stroke="currentColor" />
        <path d="M66 70h36" stroke="#fff" />
        </g>
        <path d="M36 94h88M36 112h56" stroke="#7FA4AC" strokeWidth="6" strokeLinecap="round" />
        <rect x="205" y="66" width="32" height="100" rx="7" fill="#24343A" />
        <path d="M213 82h16M213 93h16" stroke="#7FA4AC" strokeWidth="4" strokeLinecap="round" />
        <circle className="lamp" cx="221" cy="149" r="4.5" />
      </>
    ),
  },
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
  look?: ComputerLook;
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
