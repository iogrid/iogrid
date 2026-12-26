import type { Metadata } from "next";
import { AppShell } from "@/components/layout/app-shell";
import { signedIn } from "@/lib/signed-in";

export const metadata: Metadata = {
  title: { template: "%s — iogrid Provider", default: "Provider" },
};

// Not /provider/schedule: what is saved there reaches no machine yet.
const ITEMS = [
  { href: "/provider",          label: "Overview" },
  { href: "/customer/billing",  label: "Wallet" },
  { href: "/provider/earnings", label: "Earnings" },
  { href: "/provider/audit",    label: "Transparency" },
];

export default async function ProviderLayout({ children }: { children: React.ReactNode }) {
  await signedIn("/provider");
  return (
    <AppShell persona="provider" title="Provider" items={ITEMS}>
      {children}
    </AppShell>
  );
}
