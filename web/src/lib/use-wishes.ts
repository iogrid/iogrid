"use client";

import type { SoonKey } from "@/content/products";
import { browserApi } from "@/lib/api";
import { useFresh } from "@/lib/use-while-seen";

const WISHES = "/api/v1/me/wishes";

/** What the person who is signed in asked to be told of, as ioGrid has it: the same on all of his devices. */
export function useWishes() {
  const { value, failed, set } = useFresh<{ wishes?: string[] }>(WISHES);
  const all = value?.wishes ?? [];
  return {
    has: (what: string) => all.includes(what),
    /** When it cannot be known he may ask once more: the list has him once all the same. */
    settled: Boolean(value) || failed,
    wrote: (what: SoonKey) => set({ wishes: [...all, what] }),
    takeBack: async (what: SoonKey) => {
      await browserApi().del(`${WISHES}/${what}`);
      set({ wishes: all.filter((one) => one !== what) });
    },
  };
}
