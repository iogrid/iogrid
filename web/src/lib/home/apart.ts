"use client";

import * as React from "react";

import type { Sum, Wallet } from "@/lib/wallet";

/** What this browser has shown: "together", and later the day on which the number became smaller. "apart": it never became smaller here. */
const KEY = "iogrid-sum";

/** The pages with two sides left this cookie for 30 days, and they counted all of it together. */
const BEFORE = /(?:^|; )iogrid-side=/;

/**
 * True on the first day on which what is on its way stands apart from the sum, for whoever has seen the
 * larger number before. Then one line says why it is smaller. Only this browser remembers it.
 */
export function useApart({ earnings, own }: Wallet, sum: Sum): boolean {
  const [apart, setApart] = React.useState(false);
  const comes = earnings ? BigInt(earnings.waiting.amount) + BigInt(earnings.payable.amount) : 0n;
  const known = own && sum.all !== null && earnings !== null;
  const waits = known && comes > 0n;
  const stands = earnings?.in_balance != null;
  React.useEffect(() => {
    if (!known) return setApart(false);
    try {
      const store = window.localStorage;
      const today = new Date().toDateString();
      if (!stands) {
        if (waits) store.setItem(KEY, "together");
        return setApart(false);
      }
      const seen = store.getItem(KEY) ?? (BEFORE.test(document.cookie) ? "together" : "apart");
      store.setItem(KEY, seen === "together" ? (waits ? today : "apart") : seen);
      setApart(waits && store.getItem(KEY) === today);
    } catch {
      setApart(false); // the browser keeps nothing: then the number stands for itself
    }
  }, [known, waits, stands]);
  return apart;
}
