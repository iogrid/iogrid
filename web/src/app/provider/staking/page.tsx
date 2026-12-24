import { PortalShell } from "@/components/layout/portal-shell";
import { PROVIDER_NAV } from "@/app/provider/nav";
import { StakingView } from "./view";

export const metadata = { title: "Staking — iogrid" };

/**
 * /provider/staking — the lockup of a provider's earnings. Mechanics defined
 * in docs/TOKENOMICS.md §Layer-3 + §Optional bonus lockup tiers.
 */
export default function ProviderStakingPage() {
  return (
    <PortalShell
      badge="Provider"
      title="Staking"
      subtitle="Your $GRID earnings lockup, tier multiplier, and the Ping wallet your vested $GRID off-ramps to."
      nav={PROVIDER_NAV}
      activeHref="/provider/staking"
    >
      <StakingView />
    </PortalShell>
  );
}
