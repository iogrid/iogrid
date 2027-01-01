"use client";

import * as React from "react";

import { whatIsHere, type Here } from "./vpn";

/** What is in front of somebody: first what the request said, then what the browser knows better. */
export function useHere(guess: Here | null): Here | null {
  const [here, setHere] = React.useState(guess);
  React.useEffect(() => setHere(whatIsHere()), []);
  return here;
}
