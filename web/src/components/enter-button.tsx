"use client";

import Link from "next/link";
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
    <Link href={START} prefetch={false} className={className}>
      {useContext(Session) ? "Open ioGrid" : "Sign in"}
    </Link>
  );
}
