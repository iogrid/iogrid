import type { Metadata } from "next";
import { WorkspaceChoice } from "@/components/dashboard/workspace-choice";
import { AppShell } from "@/components/layout/app-shell";
import { signedIn } from "@/lib/signed-in";

export const metadata: Metadata = {
  title: { template: "%s — iogrid Customer", default: "Customer" },
};

const ITEMS = [
  { href: "/customer",           label: "Overview" },
  { href: "/customer/phones",    label: "My phones" },
  { href: "/customer/workloads", label: "Workloads" },
  { href: "/customer/api-keys",  label: "API keys" },
  { href: "/customer/billing",   label: "Billing" },
  { href: "/customer/usage",     label: "Usage" },
];

export default async function CustomerLayout({ children }: { children: React.ReactNode }) {
  await signedIn("/customer");
  return (
    <AppShell persona="customer" title="Customer" items={ITEMS}>
      <WorkspaceChoice>{children}</WorkspaceChoice>
    </AppShell>
  );
}
