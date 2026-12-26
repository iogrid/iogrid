import { redirect } from "next/navigation";

import { auth } from "@/lib/auth";

/**
 * Sends somebody to the sign-in, and back to `page` afterwards, whose browser still has the
 * cookie of a session that has ended. The middleware lets him pass: it cannot ask who is invited.
 */
export async function signedIn(page: string) {
  const session = await auth();
  if (!session?.user) redirect(`/account?${new URLSearchParams({ callbackUrl: page })}`);
  return session.user;
}
