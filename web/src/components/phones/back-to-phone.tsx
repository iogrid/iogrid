"use client";

import * as React from "react";
import { usePathname, useSearchParams } from "next/navigation";

import { PLACES } from "@/design";
import { markPaid, takeWish } from "@/lib/pay-and-open";

/**
 * Ping leads everybody back to his balance, with the number of the purchase in the address. Whoever has bought to open a
 * phone goes on into that phone from here, once. All others stay where they are.
 */
export function BackToPhone() {
  const path = usePathname();
  const topup = useSearchParams()?.get("topup");
  React.useLayoutEffect(() => {
    if (path !== PLACES.balance || !topup) return;
    const wish = takeWish(topup);
    if (!wish) return;
    markPaid(wish);
    window.location.replace(`/phone/${wish.phone}?${new URLSearchParams({ workspace: wish.workspace })}`);
  }, [path, topup]);
  return null;
}
