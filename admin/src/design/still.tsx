"use client";

/* A copy of web/src/design/still.tsx: whoever changes one changes the other. */

import * as React from "react";

import { cn } from "@/lib/utils";

interface StillProps {
  /** What stands in it has stood there for a moment: `useSettled` (lib/use-settled.ts). */
  ready: boolean;
  className?: string;
  children: React.ReactNode;
}

/**
 * Answers and buttons that have only just come. Until they are ready they take no press: the second one of a double
 * press was meant for what stood there before. What they are is seen and read at once, and the keys can go to them.
 */
export const Still = ({ ready, className, children }: StillProps) => (
  <div
    role="group"
    className={cn("still", className)}
    aria-disabled={!ready || undefined}
    onClickCapture={(e) => {
      if (ready) return;
      e.preventDefault();
      e.stopPropagation();
    }}
  >
    {children}
  </div>
);
