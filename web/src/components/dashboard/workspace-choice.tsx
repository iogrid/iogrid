"use client";

import * as React from "react";
import Link from "next/link";
import { usePathname } from "next/navigation";
import { useChosenWorkspace, useWorkspace } from "@/lib/use-workspace";
import { cn } from "@/lib/utils";

/**
 * Lets a person with more than one workspace choose, above the page that shows
 * the chosen one. The choice is in the address, so it can be linked.
 */
export function WorkspaceChoice({ children }: { children: React.ReactNode }) {
  const { id, all } = useWorkspace();
  const chosen = useChosenWorkspace();
  const pathname = usePathname();
  return (
    <>
      {all.length > 1 ? (
        <nav
          aria-label="Workspace"
          className="flex flex-wrap items-center gap-2 border-b border-border bg-card px-8 py-3 text-sm"
        >
          <span className="text-muted-foreground">Workspace</span>
          {all.map((w) => (
            <Link
              key={w.id}
              href={`${pathname}?${new URLSearchParams({ workspace: w.id })}`}
              title={w.id}
              aria-current={w.id === id ? "true" : undefined}
              className={cn(
                "rounded-md border px-3 py-1",
                w.id === id
                  ? "border-foreground font-medium"
                  : "border-border text-muted-foreground hover:text-foreground",
              )}
            >
              {w.name}
              {w.created_at ? (
                <span className="ml-2 text-xs">
                  since {new Date(w.created_at).toLocaleDateString()}
                </span>
              ) : null}
            </Link>
          ))}
        </nav>
      ) : null}
      {/* Another workspace is another page: nothing of the last one stays. */}
      <React.Fragment key={chosen}>{children}</React.Fragment>
    </>
  );
}
