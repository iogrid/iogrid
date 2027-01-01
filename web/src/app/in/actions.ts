"use server";

import type { Said } from "@/app/in/door";
import { auth, signIn } from "@/lib/auth";
import { isClosed } from "@/lib/closed";
import { codeMessage } from "@/lib/code-message";
import { door } from "@/lib/door";
import { SignInRefused } from "@/lib/identity";
import { asked, askForCode, CodeRefused, forgetCode, ledToFault } from "@/lib/sign-in-code";
import { leaveWish, wishMessage } from "@/lib/wishes";

const say = (problem?: string): Said => ({ problem, at: Date.now() });
const text = (form: FormData, name: string) => String(form.get(name) ?? "");

/**
 * The address is typed: a code, and while only invited people come in, also a place on the list.
 * Everybody gets both, for nobody may learn who is invited. The page shows the next step by
 * itself: it reads the cookie.
 */
export async function sendCode(form: FormData): Promise<Said> {
  const mail = text(form, "email");
  const before = await asked();
  const listed = before?.listed && before.email === mail; // "Send a new code"
  const wish = !isClosed() || listed ? undefined : await leaveWish({ mail, wants: text(form, "wants") });
  const problem = await askForCode(mail, isClosed() && !wish);
  return say(problem && codeMessage(problem, isClosed()));
}

/** Only a place on the list, where people sign in with a link and not with a code. */
export async function joinList(form: FormData): Promise<Said> {
  const mail = text(form, "email").trim();
  const problem = await leaveWish({ mail, wants: text(form, "wants") });
  return problem ? say(wishMessage(problem)) : { ...say(), listed: mail };
}

/** The app for the iPhone, for somebody who is signed in: with the address of his login, and with no other. */
export async function askForApp(): Promise<Said> {
  const mail = (await auth())?.user?.email;
  if (!mail) return { to: door("/vpn", "SignedOut"), at: Date.now() };
  const problem = await leaveWish({ mail, wants: "vpn" });
  return problem ? say(wishMessage(problem)) : { ...say(), listed: mail };
}

/** With the code, to the page that the person wanted. */
export async function signInWithCode(callbackUrl: string, form: FormData): Promise<Said> {
  try {
    // NextAuth lets it lead to no other website.
    const to: string = await signIn("code", { code: text(form, "code"), redirectTo: callbackUrl, redirect: false });
    if (ledToFault(to)) return say(codeMessage("fault", isClosed()));
    await forgetCode();
    return { to, at: Date.now() };
  } catch (err) {
    if (err instanceof CodeRefused) return say(codeMessage(err.code, isClosed()));
    return say(codeMessage(err instanceof SignInRefused ? "refused" : "fault", isClosed()));
  }
}

/** "Change it": the address was wrong. */
export async function anotherAddress(): Promise<void> {
  await forgetCode();
}
