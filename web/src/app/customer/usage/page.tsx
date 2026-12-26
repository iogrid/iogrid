import { PortalShell } from "@/components/layout/portal-shell";
import { CUSTOMER_NAV } from "@/app/customer/nav";
import { UsageView } from "./view";

export const metadata = { title: "Usage — iogrid" };

/**
 * /customer/usage: minutes and traffic of the last 30 days. What they cost stands on /customer/billing.
 */
export default function CustomerUsagePage() {
  return (
    <PortalShell
      badge="Customer"
      title="Usage"
      subtitle="What you used in the last 30 days."
      nav={CUSTOMER_NAV}
      activeHref="/customer/usage"
    >
      <UsageView />
    </PortalShell>
  );
}
