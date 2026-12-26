import { randomUUID } from "node:crypto";

import type { ReactNode } from "react";

import Link from "next/link";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";

/**
 * SignInPanel — the unauthenticated /account view. Server Component;
 * the sign-in handlers are passed as Server Actions from the
 * parent so the secrets stay server-side.
 */
export function SignInPanel({
  signInWithGoogle,
  signInWithEmail,
  callbackUrl,
  message,
  googleEnabled = true,
  organization,
  signInWithOrganization,
  emailEnabled = true,
  code,
  invitedOnly = false,
}: {
  signInWithGoogle: () => Promise<void>;
  signInWithEmail: (data: FormData) => Promise<void>;
  callbackUrl?: string;
  /** Why the last attempt did not work. */
  message?: string;
  /**
   * Whether Google OAuth is actually configured (real client id, not the
   * phase0 placeholder). Decided server-side; when false we hide the
   * "Continue with Google" button so users only see the working
   * magic-link path instead of a Google `invalid_client` error page.
   */
  googleEnabled?: boolean;
  /** The text on the button of the organization's issuer, when there is one. */
  organization?: string;
  signInWithOrganization?: () => Promise<void>;
  /** False where there is no mail server for the links. */
  emailEnabled?: boolean;
  /** The form for a code by mail, where there are codes. It takes the place of the link. */
  code?: ReactNode;
  /** True while the website is closed. */
  invitedOnly?: boolean;
}) {
  const ways = [
    organization && "your organization",
    googleEnabled && "Google",
    (code || emailEnabled) && "email",
  ].filter(Boolean);
  return (
    <main className="mx-auto max-w-md px-6 py-16">
      <Link href="/" className="text-sm text-muted-foreground hover:underline">
        ← Back
      </Link>
      <h1 className="mt-6 text-3xl font-bold">Sign in to iogrid</h1>
      <p className="mt-2 text-sm text-muted-foreground dark:text-muted-foreground">
        One account for both providing and consuming compute.{" "}
        {ways.length
          ? `Sign in with ${ways.join(" or ")} — your role (provider / customer / both) is chosen after first login.`
          : "Nobody can sign in here just now."}
      </p>
      {invitedOnly ? (
        <p className="mt-2 text-sm">
          ioGrid is in private beta: a sign-in {code ? "code" : "link"} is sent only to an invited address.{" "}
          <Link href="/beta" className="font-medium underline">
            Ask for an invitation
          </Link>
        </p>
      ) : null}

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
        {googleEnabled ? (
          <form action={signInWithGoogle}>
            <Button type="submit" variant="outline" className="w-full">
              Continue with Google
            </Button>
          </form>
        ) : null}
        {code ? (
          code
        ) : emailEnabled ? (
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

      {callbackUrl ? (
        <p className="mt-4 text-xs text-muted-foreground">
          You&apos;ll return to <code className="font-mono">{callbackUrl}</code>{" "}
          after sign-in.
        </p>
      ) : null}

      <p className="mt-6 text-xs text-muted-foreground">
        By continuing you agree to the iogrid Terms and Acceptable Use Policy.
      </p>
    </main>
  );
}
