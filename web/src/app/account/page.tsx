import type { Route } from "next";
import { redirect } from "next/navigation";

import { auth, signIn } from "@/lib/auth";
import { googleSignInEnabled } from "@/lib/google-oauth";
import { afterMail, signInMessage } from "@/lib/sign-in-message";
import { PortalShell } from "@/components/layout/portal-shell";
import { ACCOUNT_NAV } from "@/app/account/nav";
import { ProfileCard } from "./profile-card";
import { SignInPanel } from "./sign-in";

export const metadata = { title: "Account — iogrid" };

/**
 * /account — gateway for the identity surface.
 *
 *   - Unauthenticated: render the sign-in panel (Google OAuth + magic link).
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
    return (
      <SignInPanel
        signInWithGoogle={signInWithGoogle}
        signInWithEmail={signInWithEmail}
        callbackUrl={callbackUrl}
        message={signInMessage(error)}
        googleEnabled={googleSignInEnabled()}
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
