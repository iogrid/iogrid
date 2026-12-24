import { PortalShell } from "@/components/layout/portal-shell";
import { PROVIDER_NAV } from "@/app/provider/nav";
import { EarningsView } from "./view";

export const metadata = {
  title: "Earnings — iogrid",
};

/**
 * /provider/earnings — the recorded share of each job: so far, in the last 30
 * days, and by kind of work. Nothing is paid out yet.
 */
export default function ProvideEarningsPage() {
  return (
    <PortalShell
      badge="Provider"
      title="Earnings"
      subtitle="Your share of each job. Paying out is not open yet."
      nav={PROVIDER_NAV}
      activeHref="/provider/earnings"
    >
      <EarningsView />
    </PortalShell>
  );
}
