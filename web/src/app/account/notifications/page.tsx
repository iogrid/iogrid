import Link from "next/link";
import { PortalShell } from "@/components/layout/portal-shell";
import { ACCOUNT_NAV } from "@/app/account/nav";

export const metadata = { title: "Notifications — iogrid" };

/**
 * /account/notifications — which mails leave, and that no others do. There is nothing to
 * choose here until a service reads the choice: identity-svc keeps the one of #631 in
 * users.notification_prefs, and nothing asks for it.
 */
export default function AccountNotificationsPage() {
  return (
    <PortalShell
      badge="Account"
      title="Notifications"
      subtitle="What iogrid writes to you, and what it does not."
      nav={ACCOUNT_NAV}
      activeHref="/account/notifications"
    >
      <div className="space-y-6 text-sm">
        <section className="rounded-md border border-border bg-card p-4">
          <h2 className="text-base font-semibold">You get a mail</h2>
          <ul className="mt-2 list-disc space-y-1 pl-5">
            <li>to sign in, each time you ask for one.</li>
            <li>when another way to sign in, for example Google, is joined to your account.</li>
          </ul>
        </section>
        <section className="rounded-md border border-border bg-card p-4">
          <h2 className="text-base font-semibold">You get no mail</h2>
          <p className="mt-2">
            about your earnings, a change of your wallet, or news of iogrid. What you earned,
            and where it goes, is on the page{" "}
            <Link href="/provider/earnings" className="underline">
              Earnings
            </Link>
            .
          </p>
        </section>
      </div>
    </PortalShell>
  );
}
