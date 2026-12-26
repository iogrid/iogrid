import type { AdminNavItem } from "@/components/layout/admin-shell";

/**
 * Canonical admin nav for admin.iogrid.org (EPIC #422 Phase 1).
 *
 * Surfaces are admin-only by definition: every entry here exists for
 * staff (provider pool audit, credit, abuse rules). The strict-separation
 * invariant: NEVER add a /provide, /customer, or /vpn entry — those live
 * on iogrid.org (user-facing app), and an admin who also acts as a
 * provider hits that other host with a separate session.
 *
 * Only pages with a service behind them are here.
 */
export const ADMIN_NAV: AdminNavItem[] = [
  { href: "/", label: "Overview" },
  { href: "/providers", label: "Providers" },
  { href: "/asked", label: "Who asked" },
  { href: "/versions", label: "Versions" },
  { href: "/credit", label: "Credit" },
  { href: "/abuse", label: "Abuse rules" },
];
