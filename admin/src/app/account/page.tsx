import { randomUUID } from "node:crypto";

import Link from "next/link";
import type { Route } from "next";
import { redirect } from "next/navigation";
import { auth, signIn } from "@/lib/auth";
import { googleSignInEnabled } from "@/lib/google-oauth";
import { organizationButton } from "@/lib/organization";
import { ownPath } from "@/lib/own-path";
import { afterMail, signInMessage } from "@/lib/sign-in-message";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";

export const metadata = { title: "Sign in — iogrid admin" };

/**
 * /account — sign-in surface for the admin app (EPIC #422 Phase 1).
 *
 * Admin sessions are scoped to admin.iogrid.org via the cookie-domain
 * pin in `src/auth.config.ts`. Signing in here mints a cookie that
 * the browser will NOT send to iogrid.org or iogrid.org — that's
 * the strict-separation invariant the founder asked for.
 *
 * If an authenticated admin somehow lands here, render a tiny "you're
 * signed in" affordance with a continue link. If a non-admin
 * authenticated session lands here, the middleware has already
 * short-circuited with a 403 — they don't reach this route.
 *
 * No PortalShell / AdminShell wrapper: the sign-in surface is
 * deliberately bare so an unauthenticated user doesn't see any
 * staff-nav hints before they sign in.
 */
export default async function AdminAccountPage({
  searchParams,
}: {
  searchParams: Promise<{ callbackUrl?: string; error?: string }>;
}) {
  const session = await auth();
  const { callbackUrl, error } = await searchParams;
  const next = ownPath(callbackUrl);
  const message = signInMessage(error);
  const site = process.env.IOGRID_SITE_URL || "https://iogrid.org";

  if (session?.user) {
    return (
      <main className="mx-auto max-w-md px-6 py-16">
        <h1 className="text-2xl font-bold">You&apos;re signed in</h1>
        <p className="mt-2 text-sm text-foreground dark:text-muted-foreground">
          Signed in as <code className="font-mono">{session.user.email}</code>.
        </p>
        <p className="mt-4">
          <Link
            href={next as Route}
            className="text-sm font-medium underline"
          >
            Continue to admin console →
          </Link>
        </p>
      </main>
    );
  }

  const organization = organizationButton();
  async function signInWithOrganization() {
    "use server";
    await signIn("organization", { redirectTo: next });
  }
  async function signInWithGoogle() {
    "use server";
    await signIn("google", { redirectTo: next });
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

  return (
    <main className="mx-auto max-w-md px-6 py-16">
      <Link href="/" className="text-sm text-muted-foreground hover:underline">
        ← iogrid admin
      </Link>
      <h1 className="mt-6 text-3xl font-bold">Sign in to iogrid admin</h1>
      <p className="mt-2 text-sm text-foreground dark:text-muted-foreground">
        Staff console — provider pool and abuse rules. Your email must be on the{" "}
        <code>IOGRID_ADMIN_EMAILS</code> allowlist; no other address gets a link.
      </p>

      {message ? (
        <p
          key={randomUUID()} // a new element each time, or a screen reader is silent when it says the same again
          role="alert"
          className="mt-6 rounded-md border border-destructive/50 bg-destructive/10 p-3 text-sm text-foreground"
        >
          {message}
        </p>
      ) : null}

      <div className="mt-8 space-y-3">
        {organization ? (
          <form action={signInWithOrganization}>
            <Button type="submit" className="w-full">
              {organization}
            </Button>
          </form>
        ) : null}
        {googleSignInEnabled() ? (
          <form action={signInWithGoogle}>
            <Button type="submit" variant="outline" className="w-full">
              Continue with Google
            </Button>
          </form>
        ) : null}
        {/* Not where there is an issuer and no mail server for the links. */}
        {!organization || process.env.EMAIL_SERVER_HOST ? (
          <form action={signInWithEmail} className="space-y-2">
            <Input
              type="email"
              name="email"
              placeholder="you@example.com"
              required
              aria-label="Email"
            />
            <Button type="submit" className="w-full">
              Send magic link
            </Button>
          </form>
        ) : null}
      </div>

      {next !== "/" ? (
        <p className="mt-4 text-xs text-muted-foreground">
          You&apos;ll return to <code className="font-mono">{next}</code>{" "}
          after sign-in.
        </p>
      ) : null}

      <p className="mt-6 text-xs text-muted-foreground">
        Looking for the user-facing app?{" "}
        <a
          href={site}
          className="underline hover:text-foreground dark:hover:text-border"
        >
          {new URL(site).host}
        </a>
        .
      </p>
    </main>
  );
}
