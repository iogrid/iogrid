"use client";

import { createContext, type ReactNode, useContext } from "react";

import { START } from "@/lib/landing";

const Session = createContext(false);

/** Tells the button whether this browser has a session. It may have ended: then Home leads to the sign-in. */
export function HasSession({ value, children }: { value: boolean; children: ReactNode }) {
  return <Session.Provider value={value}>{children}</Session.Provider>;
}

/** Only for whoever has no session here: a person who is in needs no "Get started". */
export function Visitor({ children }: { children: ReactNode }) {
  return useContext(Session) ? null : children;
}

/** Without a session at once to the sign-in: a closed website would show a guest the page for strangers on the way to Home. */
const SIGN_IN = `/account?${new URLSearchParams({ callbackUrl: START })}`;

/** The way in, on every public page and every size of screen. */
export function EnterButton({ className }: { className?: string }) {
  const isIn = useContext(Session);
  return (
    // Not a <Link>: the session may have ended, and then the server leads to the sign-in.
    // eslint-disable-next-line @next/next/no-html-link-for-pages
    <a href={isIn ? START : SIGN_IN} className={className}>
      {isIn ? "Open ioGrid" : "Sign in"}
    </a>
  );
}
