import { randomUUID } from "node:crypto";

import type { Route } from "next";
import { redirect } from "next/navigation";

import { Button, Input, Trouble } from "@/design";
import { isAdminEmail } from "@/lib/admin-emails";
import { auth, signIn, signOut } from "@/lib/auth";
import { googleSignInEnabled } from "@/lib/google-oauth";
import { organizationButton } from "@/lib/organization";
import { ownPath } from "@/lib/own-path";
import { afterMail, signInMessage } from "@/lib/sign-in-message";

import { Door } from "./door";

export const metadata = { title: "Sign in" };

/**
 * The sign-in page of this app. Its cookie holds for this address alone (src/auth.config.ts): signing in
 * here is no sign-in at the website, and the other way round. Whoever is in already goes on to where he
 * wanted to go. Whoever is signed in and not on the list reads that, and can sign out.
 */
export default async function SignInPage({
  searchParams,
}: {
  searchParams: Promise<{ callbackUrl?: string; error?: string }>;
}) {
  const session = await auth();
  const { callbackUrl, error } = await searchParams;
  const next = ownPath(callbackUrl);

  if (session?.user) {
    if (isAdminEmail(session.user.email)) redirect(next as Route);
    async function leave() {
      "use server";
      await signOut({ redirectTo: "/account" });
    }
    return (
      <Door title="Not for this address" lead="Only the people who look after ioGrid come in here.">
        <p style={{ overflowWrap: "anywhere" }}>You are signed in as {session.user.email}.</p>
        <form action={leave} style={{ marginTop: 18 }}>
          <Button type="submit">Sign out</Button>
        </form>
      </Door>
    );
  }

  const message = signInMessage(error);
  const site = process.env.IOGRID_SITE_URL || "https://iogrid.org";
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
    <Door title="Sign in" lead="Only for the people who look after ioGrid. No other address gets a link.">
      {/* a new element each time, or a screen reader is silent when it says the same again */}
      {message ? <Trouble key={randomUUID()}>{message}</Trouble> : null}
      <div className="form" style={{ marginTop: message ? 24 : 0 }}>
        {organization ? (
          <form action={signInWithOrganization}>
            <Button type="submit" wide>
              {organization}
            </Button>
          </form>
        ) : null}
        {googleSignInEnabled() ? (
          <form action={signInWithGoogle}>
            <Button type="submit" look="line" wide>
              Continue with Google
            </Button>
          </form>
        ) : null}
        {/* Not where there is an issuer and no mail server for the links. */}
        {!organization || process.env.EMAIL_SERVER_HOST ? (
          <form action={signInWithEmail} className="form">
            <Input label="Your mail address" type="email" name="email" autoComplete="email" required />
            <Button type="submit" wide>
              Send me the link
            </Button>
          </form>
        ) : null}
      </div>
      <p className="small soft" style={{ marginTop: 24 }}>
        You want to use ioGrid? That is at <a href={site}>{new URL(site).host}</a>.
      </p>
    </Door>
  );
}
