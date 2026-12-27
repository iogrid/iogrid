import * as React from "react";

import { OsInside, type Os } from "@/design";
import type { ServiceKey } from "@/lib/services";

/**
 * One picture for each service. It lies over both halves: at the left the homes that share, at the right what somebody
 * gets, and the line between them crosses the seam at the same height in both. Each half is 360 by 320. The things in
 * them have the same colours by day and by night; a line has the colour of its half, and is dotted as long as the
 * service is coming.
 */

const INK = "#0e1a1e";
const WHITE = "#ffffff";
const PALE = "#dbe9ec";
const SUN = "#ffb133";
const TEAL = "#0b7c8f";
const GREEN = "#17b26a";
const ROBOT = "#3ddc84";
const LINES = "#b4cbd1";

/** The way from one to the other. `to`: where its tip is, and which way that looks. */
const Way = ({ d, to }: { d: string; to?: [x: number, y: number, turn?: number] }) => (
  <>
    <path className="way" d={d} />
    {to ? <path className="tip" d="M-13 -8 1 0-13 8z" transform={`translate(${to[0]} ${to[1]}) rotate(${to[2] ?? 0})`} /> : null}
  </>
);

/** A home, `size` wide and high, with its left upper corner at (x, y). */
const House = ({ x, y, size }: { x: number; y: number; size: number }) => (
  <g transform={`translate(${x} ${y}) scale(${size / 100})`}>
    <path d="M70 12h11v24H70z" fill={INK} />
    <path d="M13 46 50 13l37 33v47a5 5 0 0 1-5 5H18a5 5 0 0 1-5-5z" fill={WHITE} />
    <path d="M5 49 50 9l45 40" fill="none" stroke={INK} strokeWidth="8" strokeLinecap="round" strokeLinejoin="round" />
  </g>
);

const Bar = ({ x, y, w, h = 10, fill = LINES }: { x: number; y: number; w: number; h?: number; fill?: string }) => (
  <rect x={x} y={y} width={w} height={h} rx={h / 2} fill={fill} />
);

/** What a browser shows, whose frame everybody knows. */
const Browser = ({ x, y, w, h, children }: { x: number; y: number; w: number; h: number; children: React.ReactNode }) => (
  <>
    <rect x={x} y={y} width={w} height={h} rx="16" fill={WHITE} />
    <path d={`M${x} ${y + 34}V${y + 16}a16 16 0 0 1 16-16h${w - 32}a16 16 0 0 1 16 16v18z`} fill={PALE} />
    {[18, 34, 50].map((at) => (
      <circle key={at} cx={x + at} cy={y + 17} r="5" fill={TEAL} />
    ))}
    <rect x={x + 68} y={y + 8} width={w - 86} height="18" rx="9" fill={WHITE} />
    {children}
  </>
);

/** A screen on its foot, with the sign of its system. */
const Screen = ({ os, x, y }: { os: Os; x: number; y: number }) => (
  <g color={WHITE}>
    <rect x={x - 62} y={y - 42} width="124" height="84" rx="11" fill={INK} />
    <path d={`M${x - 11} ${y + 42}h22l5 17h-32z`} fill={INK} />
    <Bar x={x - 34} y={y + 56} w={68} h={9} fill={INK} />
    <OsInside os={os} x={x} y={y} size={50} />
  </g>
);

/** A star with four points: the sign of an answer that a model gives. */
const Spark = ({ x, y, size, fill }: { x: number; y: number; size: number; fill: string }) => (
  <path d="M0-1C.13-.32.32-.13 1 0 .32.13.13.32 0 1-.13.32-.32.13-1 0-.32-.13-.13-.32 0-1z" transform={`translate(${x} ${y}) scale(${size / 2})`} fill={fill} />
);

const HOMES: [Os, x: number, y: number, wire: number][] = [
  ["win", 6, 0, 78],
  ["linux", 122, 100, 178],
  ["mac", 6, 200, 278],
];

/** Three homes carry one website. */
const computers = [
  <>
    {HOMES.map(([os, x, y, at]) => (
      <React.Fragment key={os}>
        <Way d={`M${x + 100} ${at}H360`} />
        <House x={x} y={y} size={118} />
        <g color={INK}>
          <OsInside os={os} x={x + 59} y={y + 74} size={46} />
        </g>
      </React.Fragment>
    ))}
  </>,
  <>
    {HOMES.map(([os, , , at]) => (
      <Way key={os} d={`M0 ${at}H42`} to={[52, at]} />
    ))}
    <Browser x={56} y={26} w={294} h={274}>
      <rect x="74" y="76" width="258" height="112" rx="12" fill={SUN} />
      {/* a loaf */}
      <path d="M208 164v-30c-15-3-15-30 8-34 20-4 66-4 86 0 23 4 23 31 8 34v30a8 8 0 0 1-8 8h-86a8 8 0 0 1-8-8z" fill="#8a4b12" />
      <path d="M220 160v-33c-10-3-9-14 4-16 18-3 52-3 70 0 13 2 14 13 4 16v33z" fill="#fde3b4" />
      <Bar x={90} y={98} w={92} h={15} fill={INK} />
      <Bar x={90} y={122} w={66} h={15} fill={INK} />
      <rect x="90" y="150" width="62" height="24" rx="12" fill={INK} />
      <Bar x={102} y={159} w={38} h={6} fill={WHITE} />
      {[74, 164, 254].map((x) => (
        <React.Fragment key={x}>
          <rect x={x} y="202" width="78" height="54" rx="10" fill={PALE} />
          <Bar x={x} y={266} w={58} h={8} />
          <Bar x={x} y={280} w={34} h={8} fill={TEAL} />
        </React.Fragment>
      ))}
      {/* a cup, a round loaf, a jar */}
      <path d="M97 218h26v13a11 11 0 0 1-11 11h-4a11 11 0 0 1-11-11zm26 4h4a5 5 0 0 1 0 11h-5" fill={TEAL} />
      <path d="M178 238c0-26 50-26 50 0z" fill="#8a4b12" />
      <path d="M283 212h20v6h-20zm-2 9h24v18a5 5 0 0 1-5 5h-14a5 5 0 0 1-5-5z" fill="#c23b2e" />
    </Browser>
  </>,
];

const Fan = ({ x, y }: { x: number; y: number }) => (
  <g transform={`translate(${x} ${y})`}>
    <circle r="30" fill={PALE} />
    {[0, 60, 120, 180, 240, 300].map((turn) => (
      <path key={turn} d="M0-6C6-14 14-22 8-28-4-28-9-16-6-3z" fill={INK} transform={`rotate(${turn})`} />
    ))}
    <circle r="7" fill={GREEN} />
  </g>
);

/** A question goes to a graphics card, and its answer comes back. */
const models = [
  <>
    <Way d="M360 196H300" to={[290, 196, 180]} />
    <Way d="M268 252H360" />
    <House x={28} y={12} size={296} />
    <Spark x={176} y={118} size={56} fill={TEAL} />
    <Spark x={216} y={96} size={24} fill={TEAL} />
    <path d="M96 252h112v14H96z" fill="#c99b2f" />
    <rect x="82" y="162" width="188" height="94" rx="12" fill={INK} />
    <path d="M72 152h12v122H72z" fill={LINES} />
    <Fan x={130} y={209} />
    <Fan x={214} y={209} />
  </>,
  <>
    <Way d="M112 92H64c-34 0-18 104-64 104" />
    <Way d="M0 252H50" to={[60, 252]} />
    <path d="M136 52h184a26 26 0 0 1 26 26v28a26 26 0 0 1-26 26l12 22-40-22H136a26 26 0 0 1-26-26V78a26 26 0 0 1 26-26z" fill={WHITE} />
    <text x="228" y="101" textAnchor="middle" fill={INK} fontSize="25" fontWeight="600">
      Hello in Italian?
    </text>
    <rect x="64" y="206" width="186" height="92" rx="28" fill={SUN} />
    <Spark x={96} y={252} size={34} fill={INK} />
    <text x="120" y="264" fill={INK} fontSize="36" fontWeight="700">
      Ciao!
    </text>
    {/* it also speaks, and draws */}
    <g fill="none" stroke={INK} strokeWidth="5" strokeLinecap="round">
      <path d="M219 243c5 5 5 13 0 18M229 236c9 9 9 23 0 32" />
    </g>
    <rect x="264" y="206" width="86" height="92" rx="20" fill={WHITE} />
    <circle cx="326" cy="231" r="10" fill={SUN} />
    <path d="M272 284l24-36 17 23 9-11 20 24a12 12 0 0 1-8 6h-54a12 12 0 0 1-8-6z" fill={TEAL} />
  </>,
];

/** The internet, as a globe. */
const Globe = ({ x, y, r }: { x: number; y: number; r: number }) => (
  <g transform={`translate(${x} ${y}) scale(${r / 50})`} fill="none" stroke={WHITE} strokeWidth="5">
    <circle r="50" fill={TEAL} stroke="none" />
    <path d="M-47 0H47M-39-25H39M-39 25H39M0-47V47M0-47c-30 26-30 68 0 94M0-47c30 26 30 68 0 94" />
  </g>
);

/** The line of a laptop goes into another home and leaves from there. */
const vpn = [
  <>
    <Way d="M360 234H226" to={[218, 234, 180]} />
    <House x={6} y={86} size={226} />
    <path d="M206 234H142a22 22 0 0 1-22-22V84a22 22 0 0 1 22-22h64" fill="none" stroke={GREEN} strokeWidth="9" strokeLinecap="round" />
    <path d="M202 45l24 17-24 17z" fill={GREEN} />
    <circle cx="120" cy="234" r="27" fill={INK} />
    <path d="M120 219a8 8 0 0 0-5 14.300l-3 14h16l-3-14a8 8 0 0 0-5-14.300z" fill={WHITE} />
    <Globe x={284} y={62} r={52} />
  </>,
  <>
    <Way d="M66 234H0" />
    <rect x="66" y="66" width="248" height="186" rx="16" fill={INK} />
    <rect x="78" y="78" width="224" height="162" rx="6" fill={PALE} />
    <path d="M36 252h308v8a16 16 0 0 1-16 16H52a16 16 0 0 1-16-16z" fill={LINES} />
    {/* on its screen: a map, and the home at which one is seen */}
    <path d="M78 196l70-34 40 20 114-62M126 78l22 84-22 78M232 78l-20 88 40 74" fill="none" stroke={WHITE} strokeWidth="11" />
    <path d="M190 90a42 42 0 0 1 42 42c0 30-42 74-42 74s-42-44-42-74a42 42 0 0 1 42-42z" fill={GREEN} />
    <path d="M190 109l26 23h-7v20h-38v-20h-7z" fill={WHITE} />
  </>,
];

const SmallPhone = ({ os, x, ground, sign }: { os: Os; x: number; ground: string; sign: string }) => (
  <g color={sign}>
    <rect x={x} y="80" width="106" height="204" rx="20" fill={INK} />
    <rect x={x + 7} y="87" width="92" height="190" rx="14" fill={ground} />
    <OsInside os={os} x={x + 53} y={158} size={58} />
    {[0, 1, 2].map((i) => (
      <rect key={i} x={x + 19 + i * 25} y="236" width="18" height="18" rx="5" fill={WHITE} opacity="0.85" />
    ))}
  </g>
);

/** A phone runs on a Mac, and is used in a browser. */
const phones = [
  <>
    <Way d="M276 206H360" />
    <House x={28} y={12} size={296} />
    <Screen os="mac" x={176} y={190} />
  </>,
  <>
    <Way d="M0 206H42" to={[52, 206]} />
    <Browser x={56} y={26} w={294} h={274}>
      <SmallPhone os="android" x={88} ground="#203a34" sign={ROBOT} />
      <SmallPhone os="ios" x={212} ground="#4a2c5e" sign={WHITE} />
    </Browser>
  </>,
];

const CODE: [x: number, y: number, w: number, fill: string][] = [
  [130, 78, 62, SUN],
  [200, 78, 92, LINES],
  [150, 98, 104, ROBOT],
  [150, 118, 58, LINES],
  [216, 118, 74, SUN],
  [130, 138, 40, LINES],
];

/** Code goes to a Mac, and an app comes back. */
const builds = [
  <>
    <Way d="M360 196H300" to={[290, 196, 180]} />
    <Way d="M268 252H360" />
    <House x={28} y={12} size={296} />
    <Screen os="mac" x={176} y={168} />
    <Bar x={104} y={250} w={144} h={16} fill={PALE} />
    <Bar x={104} y={250} w={104} h={16} fill={GREEN} />
    <g transform="translate(252 132) rotate(35)">
      <rect x="-7" y="-4" width="14" height="78" rx="7" fill="#c67a17" />
      <rect x="-31" y="-24" width="62" height="30" rx="9" fill={INK} stroke={WHITE} strokeWidth="4" />
    </g>
  </>,
  <>
    <Way d="M112 104H64c-34 0-18 92-64 92" />
    <Way d="M0 252H50" to={[60, 252]} />
    <rect x="110" y="42" width="236" height="122" rx="16" fill={INK} stroke={TEAL} strokeWidth="3" />
    {CODE.map(([x, y, w, fill]) => (
      <Bar key={`${x} ${y}`} x={x} y={y - 12} w={w} h={9} fill={fill} />
    ))}
    <rect x="64" y="200" width="104" height="104" rx="26" fill={SUN} />
    {/* the app: a list of what to buy */}
    {[226, 252, 278].map((y) => (
      <React.Fragment key={y}>
        <path d={`M82 ${y}l6 6 11-13`} fill="none" stroke={INK} strokeWidth="6" strokeLinecap="round" strokeLinejoin="round" />
        <Bar x={110} y={y - 5} w={y === 252 ? 30 : 42} h={9} fill={INK} />
      </React.Fragment>
    ))}
    <g color={WHITE}>
      <OsInside os="ios" x={224} y={250} size={62} />
    </g>
    <g color={ROBOT}>
      <OsInside os="android" x={306} y={252} size={62} />
    </g>
  </>,
];

/** Each picture: what lies at the left, what lies at the right, and what it shows, for whoever does not see it. */
const PICTURES: Record<ServiceKey, [left: React.ReactElement, right: React.ReactElement, says: string]> = {
  computers: [computers[0]!, computers[1]!, "Three homes, with Windows, Linux and a Mac, carry one website"],
  models: [models[0]!, models[1]!, "A question goes to a graphics card in a home, and the answer comes back"],
  vpn: [vpn[0]!, vpn[1]!, "The line of a laptop goes into another home, and from there into the internet"],
  phones: [phones[0]!, phones[1]!, "A Mac in a home runs an Android and an iPhone in a browser"],
  builds: [builds[0]!, builds[1]!, "A Mac in a home builds an app for iPhone and Android from code"],
};

export const Picture = ({ of, side }: { of: ServiceKey; side: "left" | "right" }) => {
  const [left, right, says] = PICTURES[of];
  return side === "left" ? (
    <svg className="pict" viewBox="0 0 360 320" role="img" aria-label={says}>
      {left}
    </svg>
  ) : (
    <svg className="pict" viewBox="0 0 360 320" aria-hidden="true">
      {right}
    </svg>
  );
};
