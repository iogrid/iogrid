import { PortalShell } from "@/components/layout/portal-shell";
import { CUSTOMER_NAV } from "@/app/customer/nav";
import { auth } from "@/lib/auth";
import { Billing } from "./billing";

export const metadata = { title: "Wallet — iogrid" };

/**
 * /customer/billing: the tokens of a workspace and what its owner has earned, what came in and
 * went out, and buying more (docs/adr/0004-paying-for-builds.md, 0009-providers-earn.md). Ping sends a buyer back to this address.
 */
export default async function CustomerBillingPage() {
  const session = await auth();
  return (
    <PortalShell
      badge="Customer"
      title="Wallet"
      subtitle="Your tokens: what you have, buying more, and what came in and went out."
      nav={CUSTOMER_NAV}
      activeHref="/customer/billing"
    >
      <Billing person={session?.user?.id} />
    </PortalShell>
  );
}
