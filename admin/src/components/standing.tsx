"use client";

/*
 * Pages look anew by themselves, and one press here invites a person or moves GRID. So what stands on the screen stays
 * where it is: a row that was answered becomes one line in its own place, as high as it was, and what has come new waits
 * until somebody wants to see it. Where something has to move after all, nothing takes a press for a moment.
 */

import * as React from "react";

import { Still } from "@/design/still";
import type { Look } from "@/lib/look";
import { useSettled } from "@/lib/use-settled";
import { cn } from "@/lib/utils";
import { numberWord } from "@/lib/words";

import { Done } from "./cases";

/** What one list has: the keys of what came after it was drawn, and how many rows of it wait for somebody. */
interface Has {
  fresh: string[];
  open: number;
}

interface Page {
  /** Grows each time that the lists take in what is new. */
  turn: number;
  tell: (list: string, has: Has | null) => void;
  /** Takes in what is new, because somebody wants to see it: the keys go to the first row that comes. */
  show: () => void;
  /** Something moves. */
  moved: () => void;
}

const Lists = React.createContext<Page | null>(null);

/** The page around a list. */
export function useSteady(): Page {
  const page = React.useContext(Lists);
  if (!page) throw new Error("a list of what stands is used outside of <Steady>");
  return page;
}

/** Before anybody sees it. There is no such moment on the server. */
const useBeforeSeen = typeof window === "undefined" ? React.useEffect : React.useLayoutEffect;

/** Around everything on a page that has such lists. */
export function Steady({ children }: { children: React.ReactNode }) {
  const [turn, setTurn] = React.useState(0);
  const [moves, setMoves] = React.useState(0);
  const [lists, setLists] = React.useState<Record<string, Has>>({});
  const ref = React.useRef<HTMLDivElement>(null);
  const pressed = React.useRef(false);
  const ready = useSettled(`${turn} ${moves}`);

  const tell = React.useCallback<Page["tell"]>(
    (list, has) => setLists(({ [list]: _, ...others }) => (has ? { ...others, [list]: has } : others)),
    [],
  );
  const show = React.useCallback(() => {
    pressed.current = true;
    setTurn((n) => n + 1);
  }, []);
  const moved = React.useCallback(() => setMoves((n) => n + 1), []);
  const page = React.useMemo<Page>(() => ({ turn, tell, show, moved }), [turn, tell, show, moved]);
  const fresh = new Set(Object.values(lists).flatMap((has) => has.fresh)).size;
  const open = Object.values(lists).reduce((sum, has) => sum + has.open, 0);

  // Where nothing waits for a press, nothing can move away from under one.
  React.useEffect(() => {
    if (fresh && !open) setTurn((n) => n + 1);
  }, [fresh, open]);

  // The button below lies over the page. When it goes by itself, a press on its way to it falls on what lies behind.
  const floats = fresh > 0 && open > 0;
  useBeforeSeen(() => {
    if (!floats) moved();
  }, [floats, moved]);

  // What stood behind a question comes under the finger that has just answered it.
  React.useEffect(() => {
    const at = ref.current;
    at?.addEventListener("close", moved, true);
    return () => at?.removeEventListener("close", moved, true);
  }, [moved]);

  React.useEffect(() => {
    if (!pressed.current) return;
    pressed.current = false;
    ref.current?.querySelector<HTMLElement>("[data-new]")?.focus();
  }, [turn]);

  return (
    <Lists.Provider value={page}>
      <div ref={ref}>
        <Still ready={ready}>{children}</Still>
      </div>
      <div aria-live="polite">
        {floats ? (
          <button type="button" className="said" onClick={show}>
            {fresh === 1 ? "One more has come." : `${numberWord(fresh)} more have come.`} <u>{fresh === 1 ? "Show it" : "Show them"}</u>
          </button>
        ) : null}
      </div>
    </Lists.Provider>
  );
}

/** What is said about one list. */
export interface About<D, T> {
  /** What waits, in the order of the page. */
  rows: (data: D) => T[];
  /** Different in all lists of a page, but the same for the same thing. */
  key: (row: T) => string;
  /** One line about something that waited here and does not any more, because somebody else has answered. */
  gone: (row: T, data: D) => React.ReactNode;
}

interface Kept<T> {
  key: string;
  /** As the newest look has it, or as it was when it went. */
  row: T;
  /** As it was when it came. */
  first: T;
  /** The newest look has it. */
  waits: boolean;
}

export interface Place<T> extends Kept<T> {
  /** What is so now, in one line. Null as long as it waits for an answer. */
  line: React.ReactNode | null;
  /** The line is about something that was done here. */
  mine: boolean;
}

export interface Standing<D, T> {
  look: Look<D>;
  /** Null until the first look has worked. */
  places: Place<T>[] | null;
  /** So many wait, also those that do not stand here yet. */
  open: number;
  /** It was answered here. */
  say: (key: string, says: React.ReactNode) => void;
}

/** The rows of a look, each in the place that it had when it came. */
export function useStanding<D, T>(look: Look<D>, about: About<D, T>): Standing<D, T> {
  const page = useSteady();
  const { tell, moved, turn } = page;
  const list = React.useId();
  const [said, setSaid] = React.useState<Record<string, { says: React.ReactNode; at: number }>>({});
  const [seen, setSeen] = React.useState<{ data: D | null; turn: number; places: Kept<T>[]; fresh: string[] }>({
    data: null,
    turn,
    places: [],
    fresh: [],
  });

  let now = seen;
  const { data } = look;
  if (data !== null && (data !== seen.data || turn !== seen.turn)) {
    const rows = new Map(about.rows(data).map((row) => [about.key(row), row]));
    const old = new Set(seen.places.map((p) => p.key));
    const standing = seen.places.map((p) => ({ ...p, row: rows.get(p.key) ?? p.row, waits: rows.has(p.key) }));
    const all = seen.data === null || turn !== seen.turn;
    now = all
      ? {
          data,
          turn,
          places: [
            ...[...rows].map(([key, row]) => ({ key, row, first: row, waits: true })),
            ...standing.filter((p) => !p.waits),
          ],
          fresh: [],
        }
      : { data, turn, places: standing, fresh: [...rows.keys()].filter((key) => !old.has(key)) };
    setSeen(now);
  }

  const places = now.places.map((p): Place<T> => {
    const mine = said[p.key];
    // It was done here after the last look, so the list that still names it is the older one.
    if (mine && (!p.waits || mine.at >= (look.at ?? 0))) return { ...p, line: mine.says, mine: true };
    return { ...p, line: p.waits ? null : about.gone(p.row, now.data!), mine: false };
  });
  const waits = places.filter((p) => p.line === null).length;
  const fresh = now.fresh.join(" ");

  React.useEffect(() => tell(list, { fresh: fresh.split(" ").filter(Boolean), open: waits }), [tell, list, fresh, waits]);
  React.useEffect(() => () => tell(list, null), [tell, list]);
  const loaded = now.data !== null;
  useBeforeSeen(() => moved(), [moved, loaded, look.error]);

  return {
    look,
    places: loaded ? places : null,
    open: waits + now.fresh.length,
    say: (key, says) => setSaid((all) => ({ ...all, [key]: { says, at: Date.now() } })),
  };
}

interface PlaceRowProps<T> {
  place: Place<T>;
  /** The looks of the row. */
  className: string;
  testId?: string;
  children: React.ReactNode;
}

/** One place of a list: the thing itself, and once it is answered the line about it, no less high than the thing was. */
export function PlaceRow<T>({ place, className, testId, children }: PlaceRowProps<T>) {
  const { turn, moved } = useSteady();
  const ref = React.useRef<HTMLLIElement>(null);
  const height = React.useRef(0);
  const [kept, setKept] = React.useState<number | null>(null);
  const waits = place.line === null;
  const ready = useSettled(waits);
  const [born] = React.useState(turn);
  const isNew = turn > 0 && born === turn;

  /** How high it is, and 0 while something in it is open: a line that high would be a large hole, so there the page moves. */
  const measure = React.useCallback(() => {
    const row = ref.current!;
    height.current = row.querySelector("details[open]") ? 0 : row.getBoundingClientRect().height;
  }, []);
  // The browser opens it by itself, and nothing here is drawn anew by that.
  React.useEffect(() => {
    if (!waits) return;
    const row = ref.current!;
    row.addEventListener("toggle", measure, true);
    return () => row.removeEventListener("toggle", measure, true);
  }, [waits, measure]);

  useBeforeSeen(() => {
    if (waits) {
      measure();
      if (kept === null) return;
      setKept(null);
      moved();
    } else if (kept === null) {
      setKept(height.current);
      // Answered by somebody else: a question that stood open over it has gone with it, and nobody has pressed for that.
      if (!place.mine || !height.current || ref.current!.getBoundingClientRect().height > height.current) moved();
    }
  });

  return (
    <li
      ref={ref}
      className={cn(className, !waits && "was")}
      data-testid={waits ? testId : undefined}
      data-new={isNew ? "" : undefined}
      tabIndex={isNew ? -1 : undefined}
      style={kept ? { minHeight: kept } : undefined}
    >
      {waits ? (
        children
      ) : (
        <Still ready={ready}>
          <Done mine={place.mine}>{place.line}</Done>
        </Still>
      )}
    </li>
  );
}

/**
 * What stands where nothing waits. As high, and true, when something has come that is not shown yet: the button that shows it
 * lies over the page.
 */
export function Nothing({ in: lists, children }: { in: Pick<Standing<unknown, unknown>, "places" | "open">[]; children: React.ReactNode }) {
  if (!lists.every((list) => list.places?.length === 0)) return null;
  return <p className="soft none">{lists.some((list) => list.open) ? "What has come is not shown yet." : children}</p>;
}

/** Things to decide, one card each. */
export function Cases<D, T>({ list, testId, children }: { list: Standing<D, T>; testId: string; children: (row: T) => React.ReactNode }) {
  return (
    <ul className="cases">
      {list.places?.map((place) => (
        <PlaceRow key={place.key} place={place} className="case card" testId={testId}>
          {children(place.row)}
        </PlaceRow>
      ))}
    </ul>
  );
}
