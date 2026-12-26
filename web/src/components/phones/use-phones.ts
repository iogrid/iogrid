"use client";

import * as React from "react";

import { listPhones, why, type Phones } from "@/lib/phones";

/** So often the page looks again while somebody sees it: a phone starts, stops, and uses GRID. */
const AGAIN = 5_000;

/** The phones of a workspace, as they are now. */
export function usePhones(workspace: string) {
  const [all, setAll] = React.useState<Phones>();
  const [failed, setFailed] = React.useState<string>();
  const [asked, again] = React.useReducer((n: number) => n + 1, 0);
  React.useEffect(() => {
    let gone = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const look = async () => {
      clearTimeout(timer);
      if (document.visibilityState !== "hidden") {
        try {
          const now = await listPhones(workspace);
          if (gone) return;
          if (!Array.isArray(now.phones)) throw new Error("not a list");
          setAll(now);
          setFailed(undefined);
        } catch (e) {
          if (gone) return;
          setFailed(why(e));
        }
      }
      if (!gone) timer = setTimeout(look, AGAIN);
    };
    // He comes back from the window of a phone.
    const back = () => void look();
    window.addEventListener("focus", back);
    void look();
    return () => {
      gone = true;
      clearTimeout(timer);
      window.removeEventListener("focus", back);
    };
  }, [workspace, asked]);
  return { all, failed, again };
}
