"use client";

import * as React from "react";

import { browserApi } from "@/lib/api";
import type { OwnerEarnings } from "@/lib/types";

/** Whoever said where his earned GRID shall go is not asked again. Only this browser remembers it. */
const KEY = "iogrid-earned-goes";

function answered(): boolean {
  try {
    return window.localStorage.getItem(KEY) !== null;
  } catch {
    return true; // the browser keeps nothing: the question would come back each time, and the balance page has it too
  }
}

/** He has said it: not asked again. */
export function said(goesTo: NonNullable<OwnerEarnings["goes_to"]>) {
  try {
    window.localStorage.setItem(KEY, goesTo);
  } catch {
    // Then the page of the balance is where he changes it.
  }
}

/** Where what he earns goes from now on: his balance here, or a wallet of his own. */
export async function goes(goesTo: NonNullable<OwnerEarnings["goes_to"]>) {
  await browserApi().put("/api/v1/provide/earnings/choice", { goes_to: goesTo });
  said(goesTo);
}

/** Whether to ask on the plate: what he earns goes to his wallet, and he has not said yet that it shall. */
export function useAsks(goesTo: OwnerEarnings["goes_to"]): [boolean, () => void] {
  const [asks, setAsks] = React.useState(false);
  React.useEffect(() => setAsks(goesTo === "wallet" && !answered()), [goesTo]);
  return [
    asks,
    () => {
      said("wallet");
      setAsks(false);
    },
  ];
}
