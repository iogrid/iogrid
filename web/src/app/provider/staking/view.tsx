"use client";

import {
  ProviderEmptyState,
  PROVIDER_EMPTY_STAKING_SUBTITLE,
} from "@/components/dashboard/provider-empty-state";
import { WalletBalance } from "@/components/wallet/WalletBalance";
import { useProviderOwnership } from "@/lib/use-provider-ownership";
import { PingWalletCard } from "./ping-wallet-card";
import { TierLockupCard } from "./tier-lockup-card";

/**
 * The lockup of the earnings and the wallets they go to. Positions cannot be
 * opened: no service keeps any.
 */
export function StakingView() {
  const ownership = useProviderOwnership();
  if (ownership.hasProvider === false) {
    return <ProviderEmptyState subtitle={PROVIDER_EMPTY_STAKING_SUBTITLE} />;
  }
  return (
    <div className="space-y-6">
      <TierLockupCard />
      <PingWalletCard />
      <WalletBalance />
    </div>
  );
}
