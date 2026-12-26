import Link from "next/link";
import { WorkspaceChoice } from "@/components/dashboard/workspace-choice";
import { UpgradePanel } from "./panel";

export const metadata = { title: "iogrid VPN — Upgrade" };

/**
 * /vpn/upgrade — three plan cards (Plus / Pro / Enterprise) each
 * starting a Stripe Checkout session via POST /api/v1/vpn/upgrade.
 */
export default function VpnUpgradePage() {
  return (
    <main className="mx-auto max-w-4xl px-6 py-12">
      <Link href="/soon/vpn" className="text-sm text-muted-foreground hover:underline">
        ← Back to the VPN
      </Link>
      <h1 className="mt-6 text-3xl font-bold">Upgrade iogrid VPN</h1>
      <p className="mt-2 text-sm text-muted-foreground dark:text-muted-foreground">
        The free tier ships 2 GB / month. Pick a paid plan for unlimited
        bandwidth, more devices, and per-app exit selection. Pricing matches
        the /vpn marketing page — canonical numbers from docs/BUSINESS-STRATEGY.md.
      </p>
      <WorkspaceChoice>
        <UpgradePanel />
      </WorkspaceChoice>
    </main>
  );
}
