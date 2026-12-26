"use client";

import * as React from "react";

import { formatGrid } from "@/lib/grid";
import { billingOf, enough, inMinutes, listPhones, together, usedSoFar, type Phones } from "@/lib/phones";

const MINUTE = 60_000;
/** So long until the next look while there is no picture yet, or no answer. */
const SOON = 5_000;

/**
 * In the menu of an open phone: how long it is open, what that has used, and how long the rest lasts. It
 * looks again when the menu opens, and when a minute begins, because only then the numbers change.
 */
export function Used({ workspace, id }: { workspace: string; id: string }) {
  const [all, setAll] = React.useState<Phones>();
  const place = React.useRef<HTMLDivElement>(null);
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
    // He comes back from buying.
    const back = () => void look();
    // The focus comes into the menu: it has just opened. Another phone may use the same tokens by now.
    const menu = place.current?.closest("dialog");
    const opens = (e: FocusEvent) => {
      if (!(e.relatedTarget instanceof Node && menu!.contains(e.relatedTarget))) void look();
    };
    menu?.addEventListener("focusin", opens);
    window.addEventListener("focus", back);
    document.addEventListener("visibilitychange", back);
    void look();
    return () => {
      gone = true;
      clearTimeout(timer);
      menu?.removeEventListener("focusin", opens);
      window.removeEventListener("focus", back);
      document.removeEventListener("visibilitychange", back);
    };
  }, [workspace, id]);

  const phone = all?.phones.find((p) => p.id === id);
  const used = all && phone && usedSoFar(phone, all.credit);
  const left = all && phone && (together(all.phones, all.credit, all.together)?.text ?? enough(all.credit, phone.platform, phone.cost));
  return (
    <div ref={place} data-testid="used">
      {left && (
        <div className="mb-3 flex items-center justify-between gap-4 text-sm">
          <p>
            {used && (
              <strong className="font-medium">
                {inMinutes(used.minutes)} so far: {formatGrid(used.tokens)}.
              </strong>
            )}{" "}
            {left}
          </p>
          <a href={billingOf(workspace)} target="_blank" rel="noopener" className="flex min-h-11 shrink-0 items-center font-medium underline underline-offset-4">
            Buy tokens
          </a>
        </div>
      )}
    </div>
  );
}
