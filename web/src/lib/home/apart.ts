"use client";

import * as React from "react";

import type { Sum, Wallet } from "@/lib/wallet";

/** What this browser has shown: "together", and later the day on which the number became smaller. */
const KEY = "iogrid-sum";

/**
 * True on the first day on which what is on its way stands apart from the sum, for whoever has seen the
 * larger number before. Then one line says why it is smaller. Only this browser remembers it.
 */
export function useApart({ earnings, own }: Wallet, sum: Sum): boolean {
  const [apart, setApart] = React.useState(false);
  const comes = earnings ? BigInt(earnings.waiting.amount) + BigInt(earnings.payable.amount) : 0n;
  const waits = own && sum.all !== null && comes > 0n;
  const stands = earnings?.in_balance != null;
  React.useEffect(() => {
    if (!waits) return setApart(false);
    try {
      const today = new Date().toDateString();
      if (!stands) return window.localStorage.setItem(KEY, "together");
      if (window.localStorage.getItem(KEY) === "together") window.localStorage.setItem(KEY, today);
      setApart(window.localStorage.getItem(KEY) === today);
    } catch {
      setApart(false); // the browser keeps nothing: then the number stands for itself
    }
  }, [waits, stands]);
  return apart;
}
