import type { Metadata } from "next";
import { AppShell } from "@/components/layout/app-shell";
import { signedIn } from "@/lib/signed-in";

export const metadata: Metadata = {
  title: { template: "%s — iogrid Provider", default: "Provider" },
};

const ITEMS = [
  { href: "/provider",          label: "Overview" },
  { href: "/provider/audit",    label: "Transparency" },
  { href: "/provider/schedule", label: "Schedule" },
  { href: "/provider/earnings", label: "Earnings" },
];

export default async function ProviderLayout({ children }: { children: React.ReactNode }) {
  await signedIn("/provider");
  return (
    <AppShell persona="provider" title="Provider" items={ITEMS}>
      {children}
    </AppShell>
  );
}
