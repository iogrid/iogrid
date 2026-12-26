"use client";

import { useEffect } from "react";

import { SIDE_COOKIE } from "@/lib/landing";

/** Keeps in the browser that this side of the console was used last, for /start. */
export function RememberSide({ side }: { side: "customer" | "provider" }) {
  useEffect(() => {
    const secure = location.protocol === "https:" ? "; secure" : "";
    document.cookie = `${SIDE_COOKIE}=${side}; path=/; max-age=2592000; samesite=lax${secure}`;
  }, [side]);
  return null;
}
