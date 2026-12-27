"use client";

import * as React from "react";
import Link from "next/link";
import type { Route } from "next";
import { usePathname } from "next/navigation";

import { Foot } from "@/design";
import { useWorkspace } from "@/lib/use-workspace";
import { cn } from "@/lib/utils";

/** Around a page that is made of the parts of ioGrid. `decides`: one thing is decided there, so on a mobile its button stands where the bar was. */
export const Place = ({ decides, children }: { decides?: boolean; children: React.ReactNode }) => (
  <main id="page" tabIndex={-1} className={cn("io outline-none", decides ? "has-decide" : "has-bar")}>
    {children}
    <Foot />
  </main>
);

/** Whose phones they are, for whoever has more than one balance. */
export function Whose({ workspace }: { workspace: string }) {
  const { all } = useWorkspace();
  const path = usePathname();
  if (!all || all.length < 2) return null;
  return (
    <nav aria-label="Workspace" className="row" style={{ gap: "0 16px", marginBottom: 6 }}>
      {all.map((w) => (
        <Link key={w.id} href={`${path}?${new URLSearchParams({ workspace: w.id })}` as Route} className={w.id === workspace ? "txt no-underline" : "txt"} aria-current={w.id === workspace ? "true" : undefined}>
          {w.own ? "My own" : w.name}
        </Link>
      ))}
    </nav>
  );
}
