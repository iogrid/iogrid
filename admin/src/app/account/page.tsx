import { randomUUID } from "node:crypto";

import type { Route } from "next";
import { redirect } from "next/navigation";
import { after } from "next/server";

import { Button, Input, Trouble } from "@/design";
import { isAdminEmail } from "@/lib/admin-emails";
import { auth, signIn, signOut } from "@/lib/auth";
import { codeMessage } from "@/lib/code-message";
import { googleSignInEnabled } from "@/lib/google-oauth";
import { organizationButton } from "@/lib/organization";
import { ownPath } from "@/lib/own-path";
import { asked, askForCode, CODE_MINUTES, CodeRefused, forgetCode, noteUninvited, signsInByCode } from "@/lib/sign-in-code";
import { afterMail, signInMessage } from "@/lib/sign-in-message";

import { Door } from "./door";

export const metadata = { title: "Sign in" };

/** This page again, with what to say. Not inside the page: a step can take no function with it. */
const thisPage = (callbackUrl: string, problem?: string) =>
  `/account?${new URLSearchParams({ callbackUrl, ...(problem && { code: problem }) })}` as Route;

/**
 * The sign-in page of this app. Its cookie holds for this address alone (src/auth.config.ts): signing in
 * here is no sign-in at the website, and the other way round. Whoever is in already goes on to where he
 * wanted to go. Whoever is signed in and not on the list reads that, and can sign out.
 *
 * Where identity-svc mails codes there is a code and no link: the address, then its six digits. Which of the
 * two steps it is stands in a cookie, so it is still the second one when a phone has loaded the page again.
 */
export default async function SignInPage({
  searchParams,
}: {
  searchParams: Promise<{ callbackUrl?: string; error?: string; code?: string }>;
}) {
  const session = await auth();
  const { callbackUrl, error, code } = await searchParams;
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

  const byCode = await signsInByCode();
  const sent = byCode ? await asked() : undefined;
  const message = codeMessage(code) ?? signInMessage(error);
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
  async function sendCode(formData: FormData) {
    "use server";
    const email = String(formData.get("email") ?? "");
    const problem = await askForCode(email);
    if (!problem) after(() => noteUninvited(email));
    redirect(thisPage(next, problem));
  }
  async function signInWithCode(formData: FormData) {
    "use server";
    let problem: string | undefined;
    try {
      const to = await signIn("code", { code: String(formData.get("code") ?? ""), redirectTo: next, redirect: false });
      // For a fault of the settings NextAuth throws nothing: it leads back to this page.
      if (/[?&]error\b/.test(String(to))) problem = "fault";
      else await forgetCode();
    } catch (err) {
      problem = err instanceof CodeRefused ? err.code : "fault";
      if (problem === "stranger") await forgetCode(); // the code is used up
    }
    redirect(problem ? thisPage(next, problem) : (next as Route));
  }
  async function anotherAddress() {
    "use server";
    await forgetCode();
    redirect(thisPage(next));
  }

  if (sent) {
    return (
      <Door title="Look in your mail" lead={`If ${sent.email} may come in here, a code is on its way there.`}>
        {message ? <Trouble key={randomUUID()}>{message}</Trouble> : null}
        <form action={signInWithCode} className="form" style={{ marginTop: message ? 24 : 0 }}>
          <Input
            label="Six digits from the mail"
            name="code"
            inputMode="numeric"
            autoComplete="one-time-code"
            hint={`The code is good for ${CODE_MINUTES} minutes. The sender is ioGrid: look in the spam folder too.`}
            required
            autoFocus
          />
          <Button type="submit" wide>
            Sign in
          </Button>
        </form>
        <div className="form" style={{ marginTop: 24 }}>
          <form action={sendCode}>
            <input type="hidden" name="email" value={sent.email} />
            <Button type="submit" look="line" wide>
              Send a new code
            </Button>
          </form>
          <form action={anotherAddress}>
            <Button type="submit" look="line" wide>
              Use another address
            </Button>
          </form>
        </div>
      </Door>
    );
  }

  return (
    <Door title="Sign in" lead={`Only for the people who look after ioGrid. ${byCode ? "We send a code by mail. No password." : "No other address gets a link."}`}>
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
        {byCode ? (
          <form action={sendCode} className="form">
            <Input label="Your mail address" type="email" name="email" autoComplete="email" required />
            <Button type="submit" wide>
              Send me the code
            </Button>
          </form>
        ) : !organization || process.env.EMAIL_SERVER_HOST ? (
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
