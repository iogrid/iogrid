import type { Route } from "next";
import { cookies } from "next/headers";
import { redirect } from "next/navigation";

import { SIDE_COOKIE, START } from "@/lib/landing";
import { signedIn } from "@/lib/signed-in";

const SIDES = new Map<string | undefined, Route>([["customer", "/customer"], ["provider", "/provider"]]);

/**
 * /start: into the console, by way of the sign-in. To the side that this person used last in
 * this browser, and the first time to /welcome, where he chooses.
 */
export default async function StartPage() {
  await signedIn(START);
  redirect(SIDES.get((await cookies()).get(SIDE_COOKIE)?.value) ?? "/welcome");
}
