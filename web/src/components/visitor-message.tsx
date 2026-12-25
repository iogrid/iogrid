"use client";

import * as React from "react";

import { useTitle } from "@/lib/use-title";

/**
 * The part of the page that had the focus is gone when this one comes. So the focus goes to
 * its heading, and a screen reader reads it.
 */
export function FocusedHeading({ children, className }: { children: React.ReactNode; className?: string }) {
  const ref = React.useRef<HTMLHeadingElement>(null);
  React.useEffect(() => ref.current?.focus({ preventScroll: true }), []);
  return (
    <h1 ref={ref} tabIndex={-1} className={`outline-none ${className ?? ""}`}>
      {children}
    </h1>
  );
}

/** One thing that a page for a visitor has to say, and what he can do now. */
export function Message({ title, text, tab = title, children }: { title: string; text: string; tab?: string; children?: React.ReactNode }) {
  useTitle(tab); // he may be in another one
  return (
    <div className="container-page max-w-3xl py-16 sm:py-24">
      <FocusedHeading className="text-3xl font-bold tracking-tight sm:text-4xl">{title}</FocusedHeading>
      <p className="mt-4 text-lg text-muted-foreground">{text}</p>
      <div className="mt-8">{children}</div>
    </div>
  );
}
