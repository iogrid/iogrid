import type { NavItem } from "@/components/layout/portal-shell";

// The section nav for /provider/*. Defined in one place so the shell on
// every page renders the same tabs without re-declaring them.
export const PROVIDER_NAV: NavItem[] = [
  { href: "/provider", label: "Overview" },
  { href: "/customer/billing", label: "Wallet" },
  { href: "/provider/earnings", label: "Earnings" },
  { href: "/provider/audit", label: "Transparency" },
];
