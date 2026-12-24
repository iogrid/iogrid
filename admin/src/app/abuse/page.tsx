import { AdminShell } from "@/components/layout/admin-shell";
import { ADMIN_NAV } from "@/app/nav";
import { AbusePanel } from "./panel";

export const metadata = { title: "Abuse rules — iogrid admin" };

/**
 * /abuse — the filter rules of antiabuse-svc, so on-call can verify what is
 * being blocked now.
 *
 * Moved out of web/src/app/admin/abuse/ in EPIC #422 Phase 1.
 */
export default function AdminAbusePage() {
  return (
    <AdminShell
      badge="Admin"
      title="Abuse rules"
      subtitle="What antiabuse-svc blocks now. There is no queue of flagged events yet."
      nav={ADMIN_NAV}
      activeHref="/abuse"
    >
      <AbusePanel />
    </AdminShell>
  );
}
