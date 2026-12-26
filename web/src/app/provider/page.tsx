import Link from "next/link";
import { PortalShell } from "@/components/layout/portal-shell";
import { PROVIDER_NAV } from "@/app/provider/nav";
import { programHasSwitches } from "@/lib/hosts";
import { ProvideOverview } from "./overview";

export const metadata = {
  title: "Provider dashboard — iogrid",
};

/** /provider: what the owner earns, whether his machines take orders, and what ran last. */
export default function ProvideDashboardPage() {
  return (
    <PortalShell
      badge="Provider"
      title="Overview"
      subtitle="What you earn, and whether your machines take orders."
      nav={PROVIDER_NAV}
      activeHref="/provider"
      actions={
        <Link
          href="/onboard"
          className="rounded-md bg-foreground px-4 py-2 text-sm font-medium text-background hover:bg-foreground/80 dark:bg-foreground dark:text-background dark:hover:bg-muted"
        >
          Add a machine
        </Link>
      }
    >
      <ProvideOverview switches={programHasSwitches()} />
    </PortalShell>
  );
}
