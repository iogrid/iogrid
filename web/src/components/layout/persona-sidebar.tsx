"use client";
import Link from "next/link";
import { usePathname } from "next/navigation";
import { useWorkspaceLink } from "@/lib/use-workspace";
import { cn } from "@/lib/utils";

/**
 * Second-column persona sidebar — shows section nav for the ACTIVE
 * virtual app only. No leakage from other personas (the rule from
 * founder direction 2026-05-22: "we cannot dump everything in one
 * page, current tab over tab approach is super confusing").
 *
 * The header text (Provider / Customer / VPN / Account) makes the
 * context unmistakable to the user.
 */

export interface SectionNavItem {
  href: string;
  label: string;
  /** Stands under this heading, together with the ones beside it that have the same. */
  group?: string;
}

export function PersonaSidebar({
  title,
  items,
}: {
  title: string;
  items: SectionNavItem[];
}) {
  const pathname = usePathname();
  const link = useWorkspaceLink();
  return (
    <aside
      aria-label={`${title} navigation`}
      // h-full not h-screen — AppShell now puts a top header (h-14) above
      // this aside, so h-screen would overflow the parent flex. Refs #470.
      className="flex flex-col border-b border-border bg-card md:h-full md:w-56 md:border-b-0 md:border-r"
    >
      <div className="hidden border-b border-border px-5 py-4 md:block">
        <p className="text-xs font-semibold uppercase tracking-wider text-muted-foreground">
          {title}
        </p>
      </div>
      <ul className="flex flex-1 flex-wrap gap-1 p-2 md:flex-col md:flex-nowrap md:p-3">
        {items.map((it, i) => {
          const isActive =
            pathname === it.href ||
            (it.href !== "/" + title.toLowerCase() &&
              pathname.startsWith(it.href + "/"));
          return (
            <li key={it.href}>
              {it.group && it.group !== items[i - 1]?.group ? (
                <p className="hidden px-3 pb-1 pt-4 text-xs text-muted-foreground md:block">{it.group}</p>
              ) : null}
              <Link
                href={link(it.href)}
                aria-current={isActive ? "page" : undefined}
                className={cn(
                  "block rounded-md px-3 py-2 text-sm font-medium transition",
                  isActive
                    ? "bg-primary-50 text-primary-700 dark:bg-primary-900 dark:text-primary-200"
                    : "text-muted-foreground hover:bg-muted hover:text-foreground"
                )}
              >
                {it.label}
              </Link>
            </li>
          );
        })}
      </ul>
    </aside>
  );
}
