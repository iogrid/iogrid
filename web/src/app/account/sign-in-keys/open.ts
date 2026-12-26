import { auth } from "@/lib/auth";
import { type SignInKeys, signInKeysNow } from "@/lib/sign-in-keys";

/** For so long a sign-in is one of just now, as for the wallet that somebody is paid to (gateway-bff, `signInIsNew`). */
const JUST_NOW_MS = 5 * 60_000;

/**
 * Whether this sign-in was just now, and with a mail: `signedInAt` is there for no other
 * (`lib/auth.ts`). The clock of another replica may run a little ahead.
 */
export function wasJustNow(signedInAt: unknown, now = Date.now()): boolean {
  const age = now - Date.parse(String(signedInAt));
  return age > -60_000 && age <= JUST_NOW_MS;
}

/**
 * The page where the keys of Google and Apple are typed in, as it is for whoever asks: none, for
 * everybody but the one person whose user id the operator has set, and for him too as soon as
 * both are there. The page and what it sends ask this first.
 */
export async function keysPage(): Promise<{ stored: SignInKeys; justNow: boolean } | undefined> {
  const whose = process.env.IOGRID_SIGN_IN_SETUP_BY?.trim().toLowerCase();
  if (!whose) return undefined;
  const user = (await auth())?.user as { id?: string; signedInAt?: unknown } | undefined;
  if (user?.id !== whose) return undefined;
  const stored = await signInKeysNow();
  if (stored.google && stored.apple) return undefined;
  return { stored, justNow: wasJustNow(user.signedInAt) };
}
