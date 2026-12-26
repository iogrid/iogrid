"use client";

import { createContext, type ReactNode, useContext } from "react";
import Link from "next/link";

import { door } from "@/lib/door";
import { START } from "@/lib/landing";
import type { Route } from "next";

const Session = createContext(false);

/** Tells the public pages whether this browser has a session. It may have ended: then Home leads to the sign-in. */
export function HasSession({ value, children }: { value: boolean; children: ReactNode }) {
  return <Session.Provider value={value}>{children}</Session.Provider>;
}

/** The way in, at the right of the top line of every public page. */
export function EnterWord() {
  return useContext(Session) ? (
    // Not a <Link>: the session may have ended, and then the server leads to the sign-in.
    // eslint-disable-next-line @next/next/no-html-link-for-pages
    <a className="t" href={START}>
      Open ioGrid
    </a>
  ) : (
    <Link className="t" href={door() as Route}>
      Sign in
    </Link>
  );
}
