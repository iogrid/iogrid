"use client";

import { createContext, type ReactNode, useContext } from "react";

import { START } from "@/lib/landing";

const Session = createContext(false);

/** Tells the button whether this browser has a session. It may have ended: then /start leads to the sign-in. */
export function HasSession({ value, children }: { value: boolean; children: ReactNode }) {
  return <Session.Provider value={value}>{children}</Session.Provider>;
}

/** Only for whoever has no session here: a person who is in needs no "Get started". */
export function Visitor({ children }: { children: ReactNode }) {
  return useContext(Session) ? null : children;
}

/** The way in, on every public page and every size of screen. */
export function EnterButton({ className }: { className?: string }) {
  return (
    // Not a <Link>: START only sends on, and that would show an empty page on the way.
    // eslint-disable-next-line @next/next/no-html-link-for-pages
    <a href={START} className={className}>
      {useContext(Session) ? "Open ioGrid" : "Sign in"}
    </a>
  );
}
