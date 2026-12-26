import type { Route } from "next";
import { redirect } from "next/navigation";

import { auth, signIn } from "@/lib/auth";
import { closedMessage, isClosed } from "@/lib/closed";
import { siteUrl } from "@/lib/hosts";
import { landing, START } from "@/lib/landing";
import { organizationButton } from "@/lib/organization";
import { signInKeys } from "@/lib/sign-in-keys";
import { asked, signsInByCode } from "@/lib/sign-in-code";
import { afterMail, signInMessage } from "@/lib/sign-in-message";
import { PortalShell } from "@/components/layout/portal-shell";
import { ACCOUNT_NAV } from "@/app/account/nav";
import { ProfileCard } from "./profile-card";
import { anotherAddress, sendCode, signInWithCode } from "./code-actions";
import { CodeForm } from "./code-form";
import { SignInPanel } from "./sign-in";

export const metadata = { title: "Account — iogrid" };

/**
 * /account — gateway for the identity surface.
 *
 *   - Unauthenticated: render the sign-in panel (the organization's issuer,
 *     Google, Apple, a code or a link by mail).
 *   - Authenticated: render the profile card + section nav.
 *
 * NextAuth v5's `auth()` works inside a Server Component, so the
 * branching happens on the server and we never ship the sign-in form
 * to authenticated users.
 */
export default async function AccountPage({
  searchParams,
}: {
  searchParams: Promise<{ callbackUrl?: string; error?: string }>;
}) {
  const session = await auth();
  const { callbackUrl, error } = await searchParams;
  const next = landing(callbackUrl);

  if (!session?.user) {
    async function signInWithGoogle() {
      "use server";
      await signIn("google", { redirectTo: next });
    }
    async function signInWithApple() {
      "use server";
      await signIn("apple", { redirectTo: next });
    }
    async function signInWithOrganization() {
      "use server";
      await signIn("organization", { redirectTo: next });
    }
    async function signInWithEmail(formData: FormData) {
      "use server";
      const email = String(formData.get("email") ?? "");
      if (!email) return;
      const url = await afterMail(next, () =>
        signIn("nodemailer", { email, redirectTo: next, redirect: false }),
      );
      redirect(url as Route);
    }
    const organization = organizationButton();
    const keys = await signInKeys();
    const invitedOnly = isClosed();
    const byCode = await signsInByCode();
    const waiting = byCode ? await asked() : undefined;
    const sent = waiting && { email: waiting.email, at: waiting.at, ago: Math.round((Date.now() - waiting.at) / 1_000) };
    return (
      <SignInPanel
        signInWithGoogle={signInWithGoogle}
        signInWithEmail={signInWithEmail}
        message={
          (invitedOnly ? closedMessage(error) : undefined) ?? signInMessage(error)
        }
        calm={error === "HiddenAddress" || error === "AddressNotAtGoogle"}
        invitedOnly={invitedOnly}
        googleEnabled={!!keys.google}
        signInWithApple={signInWithApple}
        appleEnabled={!!keys.apple}
        organization={organization}
        signInWithOrganization={signInWithOrganization}
        code={
          byCode ? (
            <CodeForm
              sent={sent}
              sendCode={sendCode}
              // NextAuth signs nobody in for an address that is none.
              signIn={signInWithCode.bind(null, next === START ? next : new URL(next, siteUrl()).href)}
              anotherAddress={anotherAddress}
              invitedOnly={invitedOnly}
            />
          ) : undefined
        }
        emailEnabled={!!process.env.EMAIL_SERVER_HOST}
      />
    );
  }

  return (
    <PortalShell
      badge="Account"
      title="Profile"
      subtitle="The identity used for both the provider and customer sides of iogrid."
      nav={ACCOUNT_NAV}
      activeHref="/account"
    >
      <ProfileCard
        name={session.user.name ?? ""}
        email={session.user.email ?? ""}
        image={session.user.image ?? null}
      />
    </PortalShell>
  );
}
