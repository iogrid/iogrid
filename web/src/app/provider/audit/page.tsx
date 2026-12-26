import { PortalShell } from "@/components/layout/portal-shell";
import { PROVIDER_NAV } from "@/app/provider/nav";
import { AuditFeed } from "./feed";

export const metadata = {
  title: "Transparency — iogrid",
};

/**
 * /provider/audit: what the machine reports of itself, and the requests of customers
 * that looked like abuse. No service sends an event for a build, a phone or other
 * traffic. It has no block buttons: machines do not receive such a choice yet.
 */
export default function ProvideAuditPage() {
  return (
    <PortalShell
      badge="Provider"
      title="Transparency"
      subtitle="What your machine reports, and suspicious requests of customers for internet traffic. Builds and phones are listed under Earnings. You cannot block a customer, a category or a destination yet; to refuse all of them, stop the program on the machine."
      nav={PROVIDER_NAV}
      activeHref="/provider/audit"
    >
      <AuditFeed />
    </PortalShell>
  );
}
