import { AdminShell } from "@/components/layout/admin-shell";
import { ADMIN_NAV } from "@/app/nav";
import { CreditPanel } from "./panel";

export const metadata = { title: "Credit — iogrid admin" };

/** /credit — what the workspaces have to pay their iOS builds from. */
export default function AdminCreditPage() {
  return (
    <AdminShell
      badge="Admin"
      title="Credit"
      subtitle="A workspace pays each started minute of its iOS builds from this balance."
      nav={ADMIN_NAV}
      activeHref="/credit"
    >
      <CreditPanel />
    </AdminShell>
  );
}
