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
  { href: "/customer/billing",   label: "Billing" },
  { href: "/customer/usage",     label: "Usage" },
  { href: "/customer/api-keys",  label: "API keys",  group: "For developers" },
  { href: "/customer/workloads", label: "Workloads", group: "For developers" },
];

export default async function CustomerLayout({ children }: { children: React.ReactNode }) {
  const { email } = await signedIn("/customer");
  return (
    <AppShell persona="customer" title="Customer" items={ITEMS} email={email}>
      <WorkspaceChoice>{children}</WorkspaceChoice>
    </AppShell>
  );
}
