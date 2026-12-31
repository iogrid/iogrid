import * as React from "react";

import { cn } from "@/lib/utils";

import { Mark, OsInside, type Os, type OsMark } from "./os";

/**
 * A device as it stands on a table: its own box, and small on it the sign of its system (founder, 31 December). Only the
 * boxes are drawn by us: they are nobody's product picture, and the signs on them stay as their owners drew them (os.tsx).
 */
export type Box = "mini" | "laptop" | "imac" | "studio" | "tower" | "server" | "iphone" | "android";

/** What stands there when only the system is known: most Macs are laptops, and a Linux machine that serves others stands in a rack. */
const USUAL: Record<Os, Box> = { mac: "laptop", win: "tower", linux: "server", ios: "iphone", android: "android" };

/** What a computer that is no Mac says of its model. */
const WORDS = new Map<string, Box>([["laptop", "laptop"], ["desktop", "tower"], ["server", "server"]]);

/** Until 2022 Apple's names for its models said what they are. */
const APPLE: [RegExp, Box][] = [[/^MacBook/, "laptop"], [/^Macmini/, "mini"], [/^iMac/, "imac"], [/^MacPro/, "tower"]];

/** Since then they are numbers only: "Mac16,10". From Apple's pages "Identify your ... model"; a new Mac is a new number here. */
const NUMBERED = new Map<string, Box>(
  Object.entries<string>({
    mini: "14,3 14,12 16,10 16,11 17,16 18,5",
    studio: "13,1 13,2 14,13 14,14 15,14 16,9",
    imac: "15,4 15,5 16,2 16,3 18,3 18,4",
    tower: "14,8",
    laptop:
      "14,2 14,5 14,6 14,7 14,9 14,10 14,15 15,3 15,6 15,7 15,8 15,9 15,10 15,11 15,12 15,13 " +
      "16,1 16,5 16,6 16,7 16,8 16,12 16,13 17,2 17,3 17,4 17,6 17,7 17,8 17,9 17,10 17,11 17,12 17,13 18,1",
  }).flatMap(([box, numbers]) => numbers.split(" ").map((n) => [`Mac${n}`, box as Box] as const)),
);

/** The box of a model, as the program on the computer reports it. Undefined: an older program, or a model that nobody knows here. */
const boxOfModel = (os: Os, model: string) => (os === "mac" ? (NUMBERED.get(model) ?? APPLE.find(([is]) => is.test(model))?.[1]) : WORDS.get(model));

/**
 * The box: what the computer says of its model, and where that is not known, what the names say that people and
 * their systems give: "Annas-MacBook-Air", "LAPTOP-7Q2", "Mac mini". Undefined: neither says it.
 */
export function boxNamed(os: Os, names: string, model = ""): Box | undefined {
  const known = boxOfModel(os, model);
  if (known) return known;
  if (/book|laptop|thinkpad/i.test(names)) return "laptop";
  if (os !== "mac") return undefined;
  if (/imac/i.test(names)) return "imac";
  if (/studio|mac[ -]?pro/i.test(names)) return "studio";
  return /mini/i.test(names) ? "mini" : undefined;
}

interface Metal {
  top: string;
  front: string;
  side: string;
  line: string;
}
const SILVER: Metal = { top: "#EAEEF8", front: "#C3CCE0", side: "#A5B0CB", line: "#8793B4" };
const DARK: Metal = { top: "#6576AC", front: "#435185", side: "#323E69", line: "#8FA0D2" };
const INK = "#0a1330";
const SCREEN = "#0C1842";
const LIGHT = "#3DDC84";

/** Seen from a little above, so that its lid shows: there Apple has its sign too. */
const flat = (m: Metal, sign: React.ReactNode, up: number, ports: React.ReactNode) => (
  <>
    <path d={`M11 ${46 - up}V58a11 11 0 0 0 11 11h56a11 11 0 0 0 11-11V${46 - up}z`} fill={m.front} stroke={m.line} />
    <path
      d={`M31 ${13 - up}h38q8 0 10.6 7l8.4 22q2.5 8-6 8H18q-8.5 0-6-8l8.4-22q2.6-7 10.6-7z`}
      fill={m.top}
      stroke={m.line}
    />
    <g transform={`translate(50 ${31 - up}) scale(1 .8)`} color={INK}>
      {sign}
    </g>
    {ports}
    <path d="M28 69h44v1.5a2 2 0 0 1-2 2H30a2 2 0 0 1-2-2z" fill={m.side} />
  </>
);

const draw = (box: Box, os: Os, m: Metal): React.ReactElement => {
  const sign = (x: number, y: number, size: number) => <OsInside os={os} x={x} y={y} size={size} />;
  switch (box) {
    case "mini":
      return flat(
        m,
        sign(0, 0, 25),
        0,
        <>
          <path d="M25 56.5v6M32 56.5v6" stroke={INK} strokeWidth="3" strokeLinecap="round" />
          <circle cx="77" cy="59.5" r="1.9" fill={LIGHT} />
        </>,
      );
    case "studio":
      return flat(
        m,
        sign(0, 0, 22),
        8,
        <>
          <path d="M25 54.5v6M32 54.5v6M43 57.5h13" stroke={INK} strokeWidth="3" strokeLinecap="round" />
          <circle cx="77" cy="57.5" r="1.9" fill={LIGHT} />
        </>,
      );
    case "laptop":
      return (
        <>
          <rect x="16" y="9" width="68" height="50" rx="5" fill={m.front} stroke={m.line} />
          <rect x="19.5" y="12.5" width="61" height="43" rx="2.5" fill={SCREEN} />
          <g color="#fff">{sign(50, 33.5, 23)}</g>
          <path d="M5 59h90c0 6-4 9.5-10 9.5H15C9 68.5 5 65 5 59z" fill={m.top} stroke={m.line} />
          <path d="M41 59h18c0 2-1.5 3.2-3.5 3.2h-11C42.5 62.2 41 61 41 59z" fill={m.side} />
        </>
      );
    case "imac":
      return (
        <>
          <path d="M42 58h16l2 13H40z" fill={m.side} stroke={m.line} />
          <rect x="31" y="70" width="38" height="4" rx="2" fill={m.top} stroke={m.line} />
          <rect x="9" y="5" width="82" height="55" rx="5" fill={m.top} stroke={m.line} />
          <rect x="12.5" y="8.5" width="75" height="40" rx="2.5" fill={SCREEN} />
          <g color="#fff">{sign(50, 28, 22)}</g>
        </>
      );
    case "tower":
      return (
        <>
          <path d="M65 6l13 6v56l-13 6z" fill={m.side} stroke={m.line} strokeLinejoin="round" />
          <rect x="24" y="6" width="41" height="68" rx="3" fill={m.front} stroke={m.line} />
          <circle cx="44.5" cy="15.5" r="3.2" fill="none" stroke={LIGHT} strokeWidth="1.8" />
          <g color="#fff">{sign(44.5, 36, 21)}</g>
          <path d="M33 56h23M33 61h23M33 66h23" stroke={m.side} strokeWidth="2.4" strokeLinecap="round" />
        </>
      );
    case "server":
      return (
        <>
          <path d="M19 14h62l10 12H9z" fill={m.top} stroke={m.line} strokeLinejoin="round" />
          <rect x="7" y="25" width="86" height="43" rx="3.5" fill={m.front} stroke={m.line} />
          <circle cx="28" cy="46.5" r="16" fill="#F2F5FF" />
          <g color={INK}>{sign(28, 46.5, 25)}</g>
          {[33, 43.5, 54].map((y) => (
            <React.Fragment key={y}>
              <rect x="51" y={y} width="35" height="6.5" rx="2" fill={SCREEN} />
              <circle cx="81.5" cy={y + 3.25} r="1.7" fill={LIGHT} />
            </React.Fragment>
          ))}
        </>
      );
    case "iphone":
      return (
        <>
          <rect x="3" y="2" width="38" height="76" rx="9" fill={m.front} stroke={m.line} />
          <rect x="5.5" y="4.5" width="33" height="71" rx="6.8" fill="#4B2A5E" />
          <rect x="16" y="7.5" width="12" height="3.8" rx="1.9" fill="#0B0C12" />
          <g color="#fff">{sign(22, 38, 22)}</g>
          <path d="M15.5 71.5h13" stroke="#fff" strokeWidth="1.6" strokeLinecap="round" />
        </>
      );
    case "android":
      return (
        <>
          <rect x="3" y="2" width="38" height="76" rx="6" fill={m.front} stroke={m.line} />
          <rect x="5.5" y="4.5" width="33" height="71" rx="4" fill="#142C27" />
          <circle cx="22" cy="9.5" r="1.9" fill="#0B0C12" />
          <g color="#3DDC84">{sign(22, 39, 23)}</g>
          <path d="M15.5 71.5h13" stroke="#fff" strokeWidth="1.6" strokeLinecap="round" />
        </>
      );
  }
};

/** The device alone; inside a drawing with its place and its height there. */
export function DeviceInside({ os, box = USUAL[os], height, ...at }: { os: Os; box?: Box; x?: number; y?: number; height?: number }) {
  const wide = box === "iphone" || box === "android" ? 44 : 100;
  return (
    <svg viewBox={`0 0 ${wide} 80`} width={height && (height * wide) / 80} height={height} {...at} fill="none">
      {draw(box, os, os === "mac" || os === "ios" ? SILVER : DARK)}
    </svg>
  );
}

export interface DeviceProps {
  os: Os;
  /** Its box, where one knows it. */
  box?: Box;
  mark?: OsMark;
  className?: string;
}

/** One em high, as the signs are, and as wide as its box is. The words always stand beside or below it, so it is hidden from a screen reader. */
export function Device({ os, box = USUAL[os], mark, className }: DeviceProps) {
  return (
    <span className={cn("os dev", box, className)} aria-hidden="true">
      <DeviceInside os={os} box={box} />
      {mark ? <Mark says={mark} /> : null}
    </span>
  );
}
