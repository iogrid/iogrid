"use client";

import { useEffect } from "react";
import { usePathname } from "next/navigation";

import { SIDE_COOKIE } from "@/lib/landing";
import { WALLET_PAGE } from "@/lib/wallet";

/** Keeps in the browser that this side of the console was used last, for /start. The wallet belongs to both sides, and changes nothing. */
export function RememberSide({ side }: { side: "customer" | "provider" }) {
  const both = usePathname() === WALLET_PAGE;
  useEffect(() => {
    if (both) return;
    const secure = location.protocol === "https:" ? "; secure" : "";
    document.cookie = `${SIDE_COOKIE}=${side}; path=/; max-age=2592000; samesite=lax${secure}`;
  }, [side, both]);
  return null;
}
