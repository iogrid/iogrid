"use client";

import * as React from "react";
import { useTheme } from "next-themes";

import { OneOf } from "@/design";

const ALL = [
  { value: "light", word: "Day" },
  { value: "dark", word: "Night" },
  { value: "system", word: "As my device" },
];

/** What this browser keeps is only known in the browser: until then none of the three is marked. */
export function DayOrNight() {
  const { theme, setTheme } = useTheme();
  const [here, setHere] = React.useState(false);
  React.useEffect(() => setHere(true), []);
  return <OneOf label="Day or night" now={here ? theme : undefined} all={ALL} onPick={setTheme} />;
}
