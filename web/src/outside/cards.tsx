import * as React from "react";

import { FIRST_MINUTES, GRID_DOLLARS, MINUTE_GRID, VPN } from "@/content/products";
import { ButtonLink } from "@/design";
import { androidVpnDownloadUrl, macVpnDownloadUrl } from "@/lib/hosts";
import type { Service, ServiceKey } from "@/lib/services";
import { cn } from "@/lib/utils";
import { FIVE } from "@/outside/five";
import { next } from "@/outside/next";
import { Picture } from "@/outside/pictures";
import { PlaceList } from "@/outside/world/world";

const CENTS = `${MINUTE_GRID} GRID, ${MINUTE_GRID * GRID_DOLLARS * 100} cents,`;

/** What one can do with each, and the one thing to know before. */
const SAYS: Record<ServiceKey, [title: string, more: string]> = {
  vpn: ["Go online from another country.", `Tap a light on the globe of the iPhone app, and you are there. ${VPN.freeGB} GB a month are free.`],
  phones: ["An iPhone or Android in your browser.", `${CENTS} for each of the first ${FIRST_MINUTES} minutes of a day. Then nearly nothing.`],
  builds: ["Your code becomes a finished app.", `${CENTS} for each minute that it takes.`],
  computers: ["A home for your website or bot.", "Day and night, on somebody else’s computer."],
  models: ["Answers, pictures and speech.", "From AI models on somebody else’s computer."],
};

/** A phone with a picture of our app on its screen. */
export const Shot = ({ of, says }: { of: "app-on" | "app-off"; says: string }) => (
  <span className="shot">
    {/* eslint-disable-next-line @next/next/no-img-element -- one small file of our own, already in the size that it is shown in */}
    <img src={`/${of}.webp`} width={560} height={1218} alt={says} loading="lazy" />
  </span>
);

const One = ({ s }: { s: Service }) => {
  const [title, more] = SAYS[s.key];
  const [word, href] = next(s);
  // What opens says its price, also before somebody has written a sentence with it above.
  const price = s.runs && s.price && !more.includes("GRID") ? ` ${s.price}.` : "";
  return (
    <li id={s.key} className={cn("one1", `is-${s.key}`, s.runs && "runs")}>
      <div className="tx">
        <p className="st">
          {/* Whoever has a Mac or an Android phone needs no invitation once its package is there. */}
          <b>{s.name}</b> <span>{s.key === "vpn" && (macVpnDownloadUrl() || androidVpnDownloadUrl()) ? "Runs today" : s.today}</span>
        </p>
        <h3>{title}</h3>
        <p>
          {more}
          {price}
        </p>
        {s.key === "vpn" ? <PlaceList most={8} /> : null}
        <ButtonLink look={s.runs ? "line" : "word"} small href={href} about={s.name}>
          {word}
        </ButtonLink>
      </div>
      {s.key === "vpn" ? <Shot of="app-on" says="The app on an iPhone, online in California" /> : <Picture of={s.key} />}
    </li>
  );
};

/** The five services: what runs first and larger, what is coming after it. */
export const Cards = () => (
  <ul className="cards" aria-label="The five services">
    {FIVE.map((s) => (
      <One key={s.key} s={s} />
    ))}
  </ul>
);
