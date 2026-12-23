import { PortalShell } from "@/components/layout/portal-shell";
import { PROVIDER_NAV } from "@/app/provider/nav";
import { AuditFeed } from "./feed";

export const metadata = {
  title: "Transparency feed — iogrid",
};

/**
 * /provider/audit — the killer feature. Renders the live SSE feed of
 * what the provider's machine is doing right now (which categories,
 * customers, destinations, bytes). It has no block buttons: machines do not
 * receive such a choice yet.
 */
export default function ProvideAuditPage() {
  return (
    <PortalShell
      badge="Provider"
      title="Transparency feed"
      subtitle="Every workload your machine is handling, in real time. You cannot block a customer, a category or a destination yet; to refuse all of them, stop the program on the machine."
      nav={PROVIDER_NAV}
      activeHref="/provider/audit"
    >
      <AuditFeed />
    </PortalShell>
  );
}
