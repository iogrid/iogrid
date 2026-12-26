import type { Route } from "next";
import { redirect } from "next/navigation";

import { auth } from "@/lib/auth";
import { door } from "@/lib/door";

export const metadata = { title: "Sign in" };

/**
 * /account: no page of its own any more. Whoever is signed in goes on to /you, everybody else to /in,
 * with the page that he wanted and what went wrong: links and mails of before name this address.
 */
export default async function AccountPage({
  searchParams,
}: {
  searchParams: Promise<{ callbackUrl?: string; error?: string }>;
}) {
  const { callbackUrl, error } = await searchParams;
  redirect(((await auth())?.user ? "/you" : door(callbackUrl, error)) as Route);
}
