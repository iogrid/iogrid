"use client";

import * as React from "react";

/** Something loads for longer than eight seconds: from then on a page says so. */
export function useLate(loading: boolean): boolean {
  const [late, setLate] = React.useState(false);
  React.useEffect(() => {
    if (!loading) return setLate(false);
    const timer = setTimeout(() => setLate(true), 8_000);
    return () => clearTimeout(timer);
  }, [loading]);
  return late;
}
