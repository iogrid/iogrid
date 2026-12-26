import { PortalShell } from "@/components/layout/portal-shell";
import { CUSTOMER_NAV } from "@/app/customer/nav";
import { Billing } from "./billing";

export const metadata = { title: "Billing — iogrid" };

/**
 * /customer/billing: the tokens of a workspace, what came in and went out, and buying more
 * (docs/adr/0004-paying-for-builds.md). Ping sends a buyer back to this address.
 */
export default function CustomerBillingPage() {
  return (
    <PortalShell
      badge="Customer"
      title="Billing"
      subtitle="Your tokens: what you have, what you used, and buying more."
      nav={CUSTOMER_NAV}
      activeHref="/customer/billing"
    >
      <Billing />
    </PortalShell>
  );
}
