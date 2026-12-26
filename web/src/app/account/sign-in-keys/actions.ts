"use server";

import { notFound } from "next/navigation";

import type { Answer } from "@/app/account/sign-in-keys/forms";
import { keysPage } from "@/app/account/sign-in-keys/open";
import { storeKeys, type Typed } from "@/lib/sign-in-keys";
import { readApple, readGoogle } from "@/lib/typed-keys";

export async function storeGoogle(form: FormData): Promise<Answer> {
  return store("google", () => readGoogle(form));
}

export async function storeApple(form: FormData): Promise<Answer> {
  return store("apple", () => readApple(form));
}

/** Nothing of what was typed in is in an answer, in the log or in an error. */
async function store<Name extends keyof Typed>(
  name: Name,
  read: () => Typed[Name] | string | Promise<Typed[Name] | string>,
): Promise<Answer> {
  const page = await keysPage();
  const before = page?.stored[name];
  // What an operator has stored as files is not for this page.
  if (!page || (before && !before.at)) notFound();
  if (!page.justNow) {
    return { signIn: true, problem: "It is more than five minutes since you signed in. Nothing was stored. Sign in again, then type it in once more." };
  }
  const value = await read();
  if (typeof value === "string") return { problem: value };
  try {
    await storeKeys(name, value);
  } catch (err) {
    console.error(`the keys of ${name} were not stored: ${(err as Error).message}`);
    return { problem: "Nothing was stored. The fault is ours, not yours. Please try again in a few minutes." };
  }
  console.log(`the keys of ${name} were stored at /account/sign-in-keys`);
  return {
    stored: {
      at: new Date().toISOString(),
      keyId: "keyId" in value ? value.keyId : undefined,
      closed: !!page.stored[name === "google" ? "apple" : "google"],
    },
  };
}
