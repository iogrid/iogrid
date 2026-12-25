import { PortalShell } from "@/components/layout/portal-shell";
import { PROVIDER_NAV } from "@/app/provider/nav";
import { EarningsView } from "./view";

export const metadata = {
  title: "Earnings — iogrid",
};

/**
 * /provider/earnings — the owner's share of each build a customer paid for, and
 * where it is on its way to him. Nothing is paid out yet.
 */
export default function ProvideEarningsPage() {
  return (
    <PortalShell
      badge="Provider"
      title="Earnings"
      subtitle="Your share of each build. Paying out is not open yet."
      nav={PROVIDER_NAV}
      activeHref="/provider/earnings"
    >
      <EarningsView />
    </PortalShell>
  );
}
