import { AdminShell } from "@/components/layout/admin-shell";
import { ADMIN_NAV } from "@/app/nav";
import { AskedPanel } from "./panel";

export const metadata = { title: "Who asked — iogrid admin" };

/** /asked: who wants an invitation, or to hear when something opens, and the button that invites. */
export default function AskedPage() {
  return (
    <AdminShell
      badge="Admin"
      title="Who asked"
      subtitle="People who left their address at the website. Inviting one lets the address sign in and mails nothing: write to them."
      nav={ADMIN_NAV}
      activeHref="/asked"
    >
      <AskedPanel />
    </AdminShell>
  );
}
