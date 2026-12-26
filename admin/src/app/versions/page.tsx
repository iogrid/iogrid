import { AdminShell } from "@/components/layout/admin-shell";
import { ADMIN_NAV } from "@/app/nav";
import { Versions } from "./versions";

export const metadata = { title: "Versions — iogrid admin" };

/** /versions — which version of the program each machine has, and which one it should have. */
export default function AdminVersionsPage() {
  return (
    <AdminShell
      badge="Admin"
      title="Versions"
      subtitle="Which version of the program each machine has, and which one it should have."
      nav={ADMIN_NAV}
      activeHref="/versions"
    >
      <Versions />
    </AdminShell>
  );
}
