"use client";

import * as React from "react";

import { countryOf, hasBothKinds, type Kind, type Place, placesOf, USUAL } from "./places";
import { landOf, Scene } from "./scene";

/** Where a computer is there now, as our server says it. `live` is false until it has answered: then no number stands anywhere. */
const World = React.createContext<{ places: readonly Place[]; live: boolean }>({ places: USUAL, live: false });

/** `api`: the address of the server, which is another one for each installation. */
export function LivePlaces({ api, children }: { api: string; children: React.ReactNode }) {
  const [now, setNow] = React.useState<readonly Place[] | null>(null);
  React.useEffect(() => {
    const end = new AbortController();
    fetch(`${api}/v1/vpn/regions`, { signal: end.signal, credentials: "omit" })
      .then(async (answer) => (answer.ok ? placesOf(await answer.json()) : null))
      .then((places) => places?.length && setNow(places))
      .catch(() => {}); // The page says all that it has to say without it.
    return () => end.abort();
  }, [api]);
  const value = React.useMemo(() => ({ places: now ?? USUAL, live: !!now }), [now]);
  return <World.Provider value={value}>{children}</World.Provider>;
}

const count = (places: readonly Place[]) => [places.length, new Set(places.map((p) => p.country)).size] as const;

/** "31 places in 25 countries are online now." Without an answer of the server: what the lights are. */
export function HowMany() {
  const { places, live } = React.useContext(World);
  const [n, countries] = count(places);
  return (
    <p className="now" role="status">
      <i aria-hidden="true" />
      {live ? (
        <span>
          <b>{n} places</b> in {countries} {countries === 1 ? "country" : "countries"} are online now
        </span>
      ) : (
        <span>Every light is a place to go online from</span>
      )}
    </p>
  );
}

/** The two letters of a country as its flag. */
const flag = (country: string) => (country.length === 2 ? String.fromCodePoint(...[...country].map((c) => 127_397 + c.charCodeAt(0))) : "");

const KINDS: Record<Kind, string> = { home: "home", datacenter: "data center", both: "home and data center" };

/** Above the list: who needs which, once there are homes and data centers in it. Until then what the page says itself. */
export function WhoNeedsWhich({ children }: { children?: React.ReactNode }) {
  const { places } = React.useContext(World);
  const says = hasBothKinds(places) ? "Some websites work only from a home; for the others a data center does as well." : children;
  return says ? <p className="lead mt-3">{says}</p> : null;
}

/**
 * The places as a list: by country, each with its cities, and what the computers there are where that differs. `most`:
 * only so many places, for a card.
 */
export function PlaceList({ most }: { most?: number }) {
  const { places } = React.useContext(World);
  const both = hasBothKinds(places);
  const says = (p: Place) => (both ? `${p.city} (${p.kind ? KINDS[p.kind] : "not known"})` : p.city);
  const byCountry = new Map<string, Place[]>();
  for (const p of [...places].sort((a, b) => countryOf(a).localeCompare(countryOf(b)) || a.city.localeCompare(b.city))) {
    byCountry.set(p.country, [...(byCountry.get(p.country) ?? []), p]);
  }
  const all = [...byCountry];
  // For a card: from all over the world, and not the first letters of the alphabet.
  const some = most && all.length > most ? all.filter((_, i) => Math.floor((i * most) / all.length) !== Math.floor(((i - 1) * most) / all.length)) : all;
  return (
    <ul className="lands" aria-label="Places to go online from">
      {some.map(([country, cities]) => (
        <li key={country}>
          <span aria-hidden="true">{flag(country)}</span>
          <span>
            <b>{countryOf(cities[0]!)}</b> {most ? null : <small>{cities.map(says).join(", ")}</small>}
          </span>
        </li>
      ))}
    </ul>
  );
}

/** The globe. It turns by itself, can be turned by hand, and says the name of the light under the pointer. */
export function Globe({ className }: { className?: string }) {
  const { places } = React.useContext(World);
  const canvas = React.useRef<HTMLCanvasElement>(null);
  const [scene] = React.useState(() => new Scene());
  const [over, setOver] = React.useState<{ place: Place; x: number; y: number } | null>(null);
  const again = React.useRef(() => {});

  React.useEffect(() => {
    scene.show(places);
    again.current();
  }, [scene, places]);

  React.useEffect(() => {
    const box = canvas.current;
    const g = box?.getContext("2d");
    if (!box || !g) return;
    const font = getComputedStyle(box).fontFamily;
    const calm = window.matchMedia("(prefers-reduced-motion: reduce)");
    let [frame, last, seen] = [0, 0, true];
    const paint = () => {
      const size = box.clientWidth;
      const sharp = Math.min(2, window.devicePixelRatio || 1);
      if (box.width !== Math.round(size * sharp)) box.width = box.height = Math.round(size * sharp);
      g.setTransform(sharp, 0, 0, sharp, 0, 0);
      scene.draw(g, size, font);
    };
    const tick = (time: number) => {
      scene.step(last ? (time - last) / 1000 : 0);
      last = time;
      paint();
      frame = requestAnimationFrame(tick);
    };
    const start = () => {
      cancelAnimationFrame(frame);
      last = 0;
      scene.still = calm.matches;
      if (calm.matches) {
        scene.show(scene.lights.map((l) => l.place));
        scene.stand();
        paint();
      } else if (seen) frame = requestAnimationFrame(tick);
    };
    again.current = start;
    // Nobody sees it: then it costs nothing.
    const eye = new IntersectionObserver(([entry]) => {
      seen = !!entry?.isIntersecting;
      start();
      if (!seen) cancelAnimationFrame(frame);
    });
    eye.observe(box);
    calm.addEventListener("change", start);
    window.addEventListener("resize", start);
    void fetch("/land.bin")
      .then((file) => (file.ok ? file.arrayBuffer() : null))
      .then((file) => {
        if (file) scene.land = landOf(file);
        start();
      })
      .catch(() => {});
    return () => {
      cancelAnimationFrame(frame);
      eye.disconnect();
      calm.removeEventListener("change", start);
      window.removeEventListener("resize", start);
      again.current = () => {};
    };
  }, [scene]);

  const from = React.useRef<{ x: number; y: number; at: number } | null>(null);
  const moves = (e: React.PointerEvent<HTMLCanvasElement>) => {
    const { left, top } = e.currentTarget.getBoundingClientRect();
    if (from.current) {
      scene.drag(e.clientX - from.current.x, e.clientY - from.current.y, (e.timeStamp - from.current.at) / 1000);
      from.current = { x: e.clientX, y: e.clientY, at: e.timeStamp };
      return setOver(null);
    }
    const [x, y] = [e.clientX - left, e.clientY - top];
    const place = scene.find(x, y);
    scene.over = place?.id ?? null;
    scene.hold(!!place);
    setOver(place ? { place, x, y } : null);
  };
  const lets = () => {
    from.current = null;
    scene.over = null;
    scene.hold(false);
    setOver(null);
  };
  return (
    <div className={className ? `globe ${className}` : "globe"}>
      <canvas
        ref={canvas}
        role="img"
        aria-label="The earth at night, with a light at each place to go online from"
        onPointerDown={(e) => {
          if (e.pointerType === "mouse") e.currentTarget.setPointerCapture(e.pointerId);
          from.current = { x: e.clientX, y: e.clientY, at: e.timeStamp };
          scene.hold(true);
        }}
        onPointerMove={moves}
        onPointerUp={lets}
        onPointerCancel={lets}
        onPointerLeave={lets}
      />
      {over ? (
        <span className="tipp" style={{ left: over.x, top: over.y }}>
          <b>{over.place.city}</b> {countryOf(over.place)}
        </span>
      ) : null}
    </div>
  );
}
