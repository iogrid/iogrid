import type { Route } from "next";
import { redirect } from "next/navigation";

import { auth, signIn } from "@/lib/auth";
import { isClosed } from "@/lib/closed";
import { googleSignInEnabled } from "@/lib/google-oauth";
import { organizationButton } from "@/lib/organization";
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
 *     Google OAuth, magic link).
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

  if (!session?.user) {
    async function signInWithGoogle() {
      "use server";
      await signIn("google", { redirectTo: callbackUrl ?? "/" });
    }
    async function signInWithOrganization() {
      "use server";
      await signIn("organization", { redirectTo: callbackUrl ?? "/" });
    }
    async function signInWithEmail(formData: FormData) {
      "use server";
      const email = String(formData.get("email") ?? "");
      if (!email) return;
      const next = callbackUrl ?? "/";
      const url = await afterMail(next, () =>
        signIn("nodemailer", { email, redirectTo: next, redirect: false }),
      );
      redirect(url as Route);
    }
    const organization = organizationButton();
    const invitedOnly = isClosed();
    const byCode = await signsInByCode();
    const waiting = byCode ? await asked() : undefined;
    const sent = waiting && { email: waiting.email, at: waiting.at, ago: Math.round((Date.now() - waiting.at) / 1_000) };
    return (
      <SignInPanel
        signInWithGoogle={signInWithGoogle}
        signInWithEmail={signInWithEmail}
        callbackUrl={callbackUrl}
        message={
          invitedOnly && error === "AccessDenied"
            ? "We cannot sign you in with this address: ioGrid is in private beta. Use the address of your invitation, or another way to sign in."
            : signInMessage(error)
        }
        invitedOnly={invitedOnly}
        googleEnabled={googleSignInEnabled()}
        organization={organization}
        signInWithOrganization={signInWithOrganization}
        code={
          byCode ? (
            <CodeForm
              sent={sent}
              sendCode={sendCode}
              signIn={signInWithCode.bind(null, callbackUrl ?? "/")}
              anotherAddress={anotherAddress}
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
