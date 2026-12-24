import { AdminShell } from "@/components/layout/admin-shell";
import { Alarms } from "@/app/alarms";
import { ADMIN_NAV } from "@/app/nav";

export const metadata = { title: "Overview — iogrid admin" };

/**
 * / — admin console overview (EPIC #422 Phase 1).
 *
 * Replaces the legacy `/admin` route that used to live in web/.
 * Since this entire app IS the admin console, the canonical path
 * is now just `/` (no `/admin` prefix needed — admin.iogrid.org/
 * already names the surface).
 *
 * Gated by middleware (auth + IOGRID_ADMIN_EMAILS allowlist) and by
 * the BFF's RequireRole("ADMIN") on every sub-call. Server Component;
 * only the per-sub-route panels need client interactivity.
 */
export default function AdminOverviewPage() {
  return (
    <AdminShell
      badge="Admin"
      title="Staff console"
      subtitle="Alarms, provider pool, credit and abuse rules."
      nav={ADMIN_NAV}
      activeHref="/"
    >
      <Alarms />
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
        <Tile
          href="/providers"
          title="Providers"
          description="Every paired iogrid daemon + per-provider audit lookup."
        />
        <Tile
          href="/credit"
          title="Credit"
          description="What workspaces pay iOS builds from: give, refund, freeze."
        />
        <Tile
          href="/abuse"
          title="Abuse rules"
          description="What antiabuse-svc blocks now."
        />
      </div>
      <p className="mt-6 text-xs text-muted-foreground">
        Only the addresses in <code>IOGRID_ADMIN_EMAILS</code> can open these
        pages.
      </p>
    </AdminShell>
  );
}

function Tile({
  href,
  title,
  description,
}: {
  href: string;
  title: string;
  description: string;
}) {
  return (
    <a
      href={href}
      className="rounded-md border border-border bg-white p-4 transition-colors hover:border-muted-foreground dark:border-foreground dark:bg-foreground"
    >
      <p className="text-sm font-medium">{title}</p>
      <p className="mt-1 text-xs text-muted-foreground">{description}</p>
    </a>
  );
}
