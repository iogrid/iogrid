import * as React from "react";

import { DeviceInside, OsInside, type Os } from "@/design";
import type { ServiceKey } from "@/lib/services";

/** One picture for each service: what somebody gets. The things in it have the same colours by day and by night. */

const INK = "#0a1330";
const WHITE = "#ffffff";
const PALE = "#dce6fa";
const SUN = "#ffb133";
const TEAL = "#1f6fe0";
const GREEN = "#17b26a";
const ROBOT = "#3ddc84";
const LINES = "#b4c3e6";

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

/** A star with four points: the sign of an answer that a model gives. */
const Spark = ({ x, y, size, fill }: { x: number; y: number; size: number; fill: string }) => (
  <path d="M0-1C.13-.32.32-.13 1 0 .32.13.13.32 0 1-.13.32-.32.13-1 0-.32-.13-.13-.32 0-1z" transform={`translate(${x} ${y}) scale(${size / 2})`} fill={fill} />
);

/** A website. */
const computers = (
  <>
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
  </>
);

/** A question, and its answer. */
const models = (
  <>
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
  </>
);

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

/** Phones in a browser. */
const phones = (
  <>
    <Browser x={56} y={26} w={294} h={274}>
      <SmallPhone os="android" x={88} ground="#203a34" sign={ROBOT} />
      <SmallPhone os="ios" x={212} ground="#4a2c5e" sign={WHITE} />
    </Browser>
  </>
);

const CODE: [x: number, y: number, w: number, fill: string][] = [
  [130, 78, 62, SUN],
  [200, 78, 92, LINES],
  [150, 98, 104, ROBOT],
  [150, 118, 58, LINES],
  [216, 118, 74, SUN],
  [130, 138, 40, LINES],
];

/** Code, and the app. */
const builds = (
  <>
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
    <DeviceInside os="ios" x={204} y={192} height={120} />
    <DeviceInside os="android" x={280} y={192} height={120} />
  </>
);

const MacWindow = ({ children }: { children: React.ReactNode }) => (
  <>
    <rect x="30" y="14" width="260" height="176" rx="16" fill={WHITE} />
    <path d="M30 44V30a16 16 0 0 1 16-16h228a16 16 0 0 1 16 16v14z" fill={PALE} />
    {[48, 64, 80].map((x) => (
      <circle key={x} cx={x} cy="29" r="5" fill={TEAL} />
    ))}
    {children}
  </>
);

const Arrow = ({ x, y }: { x: number; y: number }) => (
  <path d="M0 0v25l6-5.5 4 9 5-2.2-4-8.8h8.5z" transform={`translate(${x} ${y})`} fill={INK} stroke={WHITE} strokeWidth="2.5" strokeLinejoin="round" />
);

/** What a Mac shows while the VPN comes onto it: the file, the button, and the sign with the switch. The words beside them say the same. */
const MAC = [
  <MacWindow key="file">
    <path d="M114 82l46-20 46 20-46 20z" fill="#fde3b4" />
    <path d="M114 82v42l46 20v-42z" fill={SUN} />
    <path d="M206 82v42l-46 20v-42z" fill="#e0902a" />
    <path d="M137 72l46 20v16l-9-4v-8l-46-20z" fill={WHITE} opacity="0.85" />
    <rect x="98" y="154" width="124" height="24" rx="8" fill={TEAL} />
    <text x="160" y="171" textAnchor="middle" fill={WHITE} fontSize="14" fontWeight="600">
      iogrid-vpn.pkg
    </text>
    <Arrow x={188} y={112} />
  </MacWindow>,
  <MacWindow key="button">
    <text x="52" y="76" fill={INK} fontSize="20" fontWeight="700">
      ioGrid VPN
    </text>
    <Bar x={52} y={92} w={196} h={8} />
    <Bar x={52} y={108} w={164} h={8} />
    <Bar x={52} y={124} w={180} h={8} />
    <rect x="100" y="148" width="76" height="28" rx="8" fill={PALE} />
    <rect x="184" y="148" width="88" height="28" rx="8" fill={TEAL} />
    <text x="228" y="167" textAnchor="middle" fill={WHITE} fontSize="14" fontWeight="600">
      Continue
    </text>
    <Arrow x={260} y={164} />
  </MacWindow>,
  <React.Fragment key="switch">
    <rect x="30" y="14" width="260" height="28" rx="9" fill={PALE} />
    <Bar x={42} y={24} w={44} h={8} />
    <Bar x={228} y={24} w={20} h={8} />
    <Bar x={256} y={24} w={24} h={8} />
    <rect x="183" y="16" width="34" height="24" rx="7" fill={SUN} />
    <circle cx="200" cy="28" r="8.5" fill="none" stroke={INK} strokeWidth="1.8" />
    <path d="M1-5.2l-4.6 6h3.8L-1 5.2l4.6-6H-.2z" transform="translate(200 28) rotate(90)" fill={INK} />
    <path d="M192 54l8-8 8 8z" fill={WHITE} />
    <rect x="122" y="53" width="156" height="137" rx="16" fill={WHITE} />
    <circle cx="200" cy="94" r="32" fill={TEAL} />
    <g fill={SUN}>
      {[[186, 82], [206, 76], [217, 93], [193, 104], [208, 112]].map(([x, y]) => (
        <circle key={x} cx={x} cy={y} r="3.2" />
      ))}
    </g>
    <text x="200" y="148" textAnchor="middle" fill={INK} fontSize="16" fontWeight="700">
      Where to?
    </text>
    <rect x="178" y="156" width="44" height="24" rx="12" fill={SUN} />
    <circle cx="210" cy="168" r="9.5" fill={WHITE} />
  </React.Fragment>,
] as const;

export const MacPicture = ({ step }: { step: 0 | 1 | 2 }) => (
  <svg className="pict" viewBox="24 8 272 188" aria-hidden="true">
    {MAC[step]}
  </svg>
);

/** Each picture, and what it shows, for whoever does not see it. The VPN has one of its app instead. */
const PICTURES: Record<Exclude<ServiceKey, "vpn">, [React.ReactElement, says: string]> = {
  computers: [computers, "A website in a browser, with bread and coffee"],
  models: [models, "A question, and the answer as speech and as a picture"],
  phones: [phones, "An Android and an iPhone in the window of a browser"],
  builds: [builds, "Code, and the app for iPhone and Android that it becomes"],
};

export const Picture = ({ of }: { of: Exclude<ServiceKey, "vpn"> }) => (
  <svg className="pict" viewBox="44 20 316 292" role="img" aria-label={PICTURES[of][1]}>
    {PICTURES[of][0]}
  </svg>
);
