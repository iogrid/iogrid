import * as React from "react";

import { cn } from "@/lib/utils";

/** What a place is about: what comes in, what goes out, trouble, or the dark one of the people who look after ioGrid. */
export type Tone = "sun" | "night" | "bad" | "ink";

/** The classes of a place. `on`: it runs now, and only then it has its full colour. */
export const tone = (of: Tone, on = false) => cn("field", of, on && "on");

export interface FieldProps extends React.HTMLAttributes<HTMLElement> {
  tone: Tone;
  on?: boolean;
  as?: "section" | "div" | "header";
}

/** A place with a colour. Every part inside takes its colours from it. */
export function Field({ tone: of, on, as: Part = "section", className, ...rest }: FieldProps) {
  return <Part className={cn(tone(of, on), className)} {...rest} />;
}
