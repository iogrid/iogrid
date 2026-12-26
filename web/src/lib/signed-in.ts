import type { Route } from "next";
import { redirect } from "next/navigation";

import { auth } from "@/lib/auth";
import { door } from "@/lib/door";

/** What a page has in its address behind "?". */
export type Query = Record<string, string | string[] | undefined>;

/** The address of a page with it, for the way back. */
export function withQuery(page: string, query: Query): string {
  const all = new URLSearchParams(Object.entries(query).filter((q): q is [string, string] => typeof q[1] === "string")).toString();
  return all ? `${page}?${all}` : page;
}

/**
 * Sends somebody to the sign-in, and back to `page` afterwards, whose browser still has the
 * cookie of a session that has ended. The middleware lets him pass: it cannot ask who is invited.
 */
export async function signedIn(page: string) {
  const session = await auth();
  if (!session?.user) redirect(door(page) as Route);
  return session.user;
}
