"use client";

import * as React from "react";

import { atMost } from "@/design";
import { forHowLong, lasts, listPhones, nextMinutes, usedSoFar, type Phone, type Phones } from "@/lib/phones";

const MINUTE = 60_000;
/** So long until the next look while there is no picture yet, or no answer. */
const SOON = 5_000;

/**
 * What an open phone has cost, and how long the rest lasts. It looks again when a minute begins, because only then the
 * numbers change, and when he comes back or asks: another phone may use the same GRID by now, or he has bought some.
 */
export function useCost(workspace: string, id: string) {
  const [all, setAll] = React.useState<Phones>();
  const [asked, again] = React.useReducer((n: number) => n + 1, 0);
  React.useEffect(() => {
    let gone = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const look = async () => {
      clearTimeout(timer);
      let next = SOON;
      if (document.visibilityState !== "hidden") {
        try {
          const now = await listPhones(workspace);
          if (gone) return;
          if (!Array.isArray(now.phones)) throw new Error("not a list");
          setAll(now);
          const since = now.phones.find((p) => p.id === id)?.opening?.picture_at;
          if (since) next = MINUTE - (Math.max(0, Date.now() - Date.parse(since)) % MINUTE) + 1_000;
        } catch {
          // The last numbers stay. They are at most some minutes old, and the page says itself when it has no line.
        }
      }
      if (gone) return;
      clearTimeout(timer);
      timer = setTimeout(look, next);
    };
    const back = () => void look();
    window.addEventListener("focus", back);
    document.addEventListener("visibilitychange", back);
    void look();
    return () => {
      gone = true;
      clearTimeout(timer);
      window.removeEventListener("focus", back);
      document.removeEventListener("visibilitychange", back);
    };
  }, [workspace, id, asked]);
  return { cost: React.useMemo(() => costOf(all, id), [all, id]), again };
}

export interface Cost {
  phone: Phone;
  free: boolean;
  /** Billionths of a GRID since it was opened. Undefined: nobody can say it now. */
  used?: bigint;
  /** What the next minutes cost. */
  next?: string;
  /** "178" */
  left?: string;
  /** "enough for 7 full days" */
  enough?: string;
}

function costOf(all: Phones | undefined, id: string): Cost | undefined {
  const phone = all?.phones.find((p) => p.id === id);
  if (!phone) return undefined;
  const { credit, together: sum } = all!;
  const free = !!phone.cost?.free;
  const used = usedSoFar(phone, credit);
  const its = lasts(credit, phone.platform, phone.cost);
  // Phones that are open at the same time use the same GRID.
  const several = sum && sum.phones > 1 ? sum : undefined;
  const minutes = several ? several.minutes : its ? Number(its.minutes) : undefined;
  return {
    phone,
    free,
    used: used ? BigInt(used.tokens) : free ? 0n : undefined,
    next: phone.cost && nextMinutes(phone.cost),
    left: credit && !credit.frozen ? atMost(BigInt(credit.balance)) : undefined,
    enough:
      credit?.frozen || minutes === undefined || (free && !several)
        ? undefined
        : `enough for ${forHowLong(minutes)}${several ? `, for ${several.phones === 2 ? "both" : `all ${several.phones}`} phones that are open` : ""}`,
  };
}
