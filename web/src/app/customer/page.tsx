import { PortalShell } from "@/components/layout/portal-shell";
import { CUSTOMER_NAV } from "@/app/customer/nav";
import { CustomerOverview } from "./overview";

export const metadata = {
  title: "Customer dashboard — iogrid",
};

/**
 * /customer: the phones and the balance first, then what was used this month.
 */
export default function CustomerDashboardPage() {
  return (
    <PortalShell
      badge="Customer"
      title="Overview"
      subtitle="Your phones, your tokens, and what you used this month."
      nav={CUSTOMER_NAV}
      activeHref="/customer"
    >
      <CustomerOverview />
    </PortalShell>
  );
}
