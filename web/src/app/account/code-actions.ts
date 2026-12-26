"use server";

import type { Said } from "@/app/account/code-form";
import { signIn } from "@/lib/auth";
import { isClosed } from "@/lib/closed";
import { codeMessage } from "@/lib/code-message";
import { SignInRefused } from "@/lib/identity";
import { askForCode, CodeRefused, forgetCode } from "@/lib/sign-in-code";

const say = (problem?: string): Said => ({ problem, at: Date.now() });

/** "Send me a code" and "Send a new one". The page shows the next step by itself: it reads the cookie. */
export async function sendCode(form: FormData): Promise<Said> {
  const problem = await askForCode(String(form.get("email") ?? ""));
  return say(problem && codeMessage(problem, isClosed()));
}

/** "Sign in": with the code, to the page that the person wanted. */
export async function signInWithCode(callbackUrl: string, form: FormData): Promise<Said> {
  try {
    // NextAuth lets it lead to no other website.
    const to: string = await signIn("code", { code: String(form.get("code") ?? ""), redirectTo: callbackUrl, redirect: false });
    await forgetCode();
    return { to, at: Date.now() };
  } catch (err) {
    if (err instanceof CodeRefused) return say(codeMessage(err.code, isClosed()));
    return say(codeMessage(err instanceof SignInRefused ? "refused" : "fault", isClosed()));
  }
}

/** "Another address". */
export async function anotherAddress(): Promise<void> {
  await forgetCode();
}
