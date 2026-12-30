import * as React from "react";
import Link from "next/link";
import type { Route } from "next";

import { Skip } from "@/design/frame";
import { Logo } from "@/design/small";
import { auth, signOut } from "@/lib/auth";

import { Mine } from "./mine";

/** The dark line at the top. It lies on the dark head that every page of ours begins with. */
const ON_INK = { "--tl": "#fff", "--tr": "#fff" } as React.CSSProperties;

export function Top({ children }: { children?: React.ReactNode }) {
  return (
    <header className="top" style={ON_INK}>
      <Link className="logo l" href="/">
        <Logo />
        <span className="vh">io Grid home,</span> <span className="tag">inside</span>
      </Link>
      {children}
    </header>
  );
}

const PLACES = [
  ["today", "/", "Today"],
  ["network", "/network", "Network"],
  ["people", "/people", "People"],
] as const;

export interface ShellProps {
  /** Which of the three places the page belongs to. */
  here?: "today" | "network" | "people";
  children: React.ReactNode;
}

/**
 * Around every page of the people who look after ioGrid: the logo, the three places, who is signed in, and
 * the foot. It shows nothing that the website has: whoever also uses ioGrid does that there, with a
 * sign-in of its own.
 */
export async function Shell({ here, children }: ShellProps) {
  const address = (await auth())?.user?.email ?? "";

  async function leave() {
    "use server";
    await signOut({ redirectTo: "/account" });
  }

  return (
    <div className="io flex min-h-screen flex-col">
      <Skip />
      <Top>
        <nav className="me" aria-label="Main">
          {PLACES.map(([name, href, word]) => (
            <Link key={name} className="t" href={href as Route} aria-current={here === name ? "page" : undefined}>
              {word}
            </Link>
          ))}
          <Mine address={address} leave={leave} />
        </nav>
      </Top>
      <main id="page" className="flex-1">
        {children}
      </main>
      <footer className="foot">
        <div>
          <Link href={"/versions" as Route}>Versions</Link>
          <Link href={"/abuse" as Route}>Rules</Link>
        </div>
      </footer>
    </div>
  );
}
