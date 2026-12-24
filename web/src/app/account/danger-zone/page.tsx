import { PortalShell } from "@/components/layout/portal-shell";
import { ACCOUNT_NAV } from "@/app/account/nav";

export const metadata = { title: "Danger zone — iogrid" };

/**
 * /account/danger-zone — how to delete an account. identity-svc deletes one only
 * after a second proof of identity (step-up), which the website cannot give yet.
 */
export default function AccountDangerZonePage() {
  return (
    <PortalShell
      badge="Account"
      title="Danger zone"
      subtitle="Things that cannot be undone."
      nav={ACCOUNT_NAV}
      activeHref="/account/danger-zone"
    >
      <section className="rounded-md border border-destructive/40 bg-destructive/10 p-4">
        <h2 className="text-sm font-semibold text-destructive">
          Delete account
        </h2>
        <p className="mt-1 text-sm text-foreground">
          You cannot do this on the website yet. Write to{" "}
          <a href="mailto:support@iogrid.org" className="underline">
            support@iogrid.org
          </a>{" "}
          from the address of your account, and we delete it for you.
        </p>
      </section>
    </PortalShell>
  );
}
