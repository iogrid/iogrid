import { PortalShell } from "@/components/layout/portal-shell";
import { ACCOUNT_NAV } from "@/app/account/nav";
import { WalletsView } from "./view";

export const metadata = { title: "Wallets — iogrid" };

/**
 * /account/wallets — manages the Solana wallets bound to the user's
 * identity. Customers may bind one to pay in $GRID for the 20% discount.
 *
 * The page is a thin shell that delegates to a client component for
 * the wallet-adapter interactivity (signMessage, connection state).
 */
export default function WalletsPage() {
  return (
    <PortalShell
      badge="Account"
      title="Wallets"
      subtitle="Bind one or more Solana wallets to your iogrid identity. Customers who pay in $GRID get a 20% discount. The wallet for your earnings is connected on your earnings page."
      nav={ACCOUNT_NAV}
      activeHref="/account/wallets"
    >
      <WalletsView />
    </PortalShell>
  );
}
