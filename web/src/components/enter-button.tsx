"use client";

import Link from "next/link";
import { createContext, useContext } from "react";

import { START } from "@/lib/landing";

/** Whether this browser has a session. It may have ended: then /start leads to the sign-in. */
export const HasSession = createContext(false);

/** The way in, on every public page and every size of screen. */
export function EnterButton({ className }: { className?: string }) {
  return (
    <Link href={START} prefetch={false} className={className}>
      {useContext(HasSession) ? "Open ioGrid" : "Sign in"}
    </Link>
  );
}
