/**
 * Server-only helper to decide whether Google OAuth sign-in is actually
 * usable in the current environment.
 *
 * In prod the `GOOGLE_CLIENT_ID` secret is seeded with a
 * `phase0-placeholder` value until an operator provisions a real OAuth
 * client in the Google Cloud Console (a genuinely Console-UI-only step).
 * With the placeholder in place, NextAuth still *lists* the Google
 * provider, but redirecting a user to Google returns an `invalid_client`
 * error page — a worse experience than not offering the button at all.
 *
 * `googleSignInEnabled()` returns `false` when the client id is unset or
 * still the placeholder, so the sign-in panel can hide the "Continue
 * with Google" button and show only the working magic-link path.
 *
 * NOTE: this reads `process.env.GOOGLE_CLIENT_ID`, which is never exposed
 * to the browser. It MUST only be called from server components / server
 * actions / route handlers.
 */
export function googleSignInEnabled(
  clientId: string | undefined = process.env.GOOGLE_CLIENT_ID,
): boolean {
  if (!clientId) return false;
  const trimmed = clientId.trim();
  if (trimmed.length === 0) return false;
  // Reject the phase0 placeholder seed in any casing / surrounding form.
  if (trimmed.toLowerCase().includes("phase0-placeholder")) return false;
  if (trimmed.toLowerCase() === "placeholder") return false;
  return true;
}

interface SignIn {
  account?: { provider: string } | null;
  profile?: {
    email?: string | null;
    email_verified?: boolean | null;
    name?: string | null;
    picture?: string | null;
  };
}

/**
 * Whether this is one address that means the same to everybody who reads it:
 * without white space, control characters, quotes or a second part. Nor the
 * Kelvin sign: its small letter is a k, so it would become somebody else's.
 */
export function isPlainAddress(address: string): boolean {
  return /^[^\s\p{C}\u212a@"(),:;<>[\]\\]+@[^\s\p{C}\u212a@"(),:;<>[\]\\]+$/u.test(address);
}

/**
 * Whether the address of a sign-in is proven, or the page that says why not. A
 * link by e-mail proves it; everybody else (Google, the organization's issuer)
 * has to say so, or somebody could take over the account of the person whose
 * address they typed in there.
 */
export function addressIsProven({ account, profile }: SignIn): boolean | string {
  if (account?.provider === "nodemailer") return true;
  if (profile?.email_verified === true && isPlainAddress(profile.email ?? "")) return true;
  return account?.provider === "organization" && "/account?error=AddressNotProven";
}

/**
 * Who has just signed in, with the proven address in small letters. The user in
 * NextAuth's table has the name of whoever had the address first, so the name
 * comes from there only after a link by e-mail, which brings none.
 */
export function provenPerson({
  account,
  profile,
  user,
}: SignIn & {
  user: { email?: string | null; name?: string | null; image?: string | null };
}) {
  const { email, name, picture } =
    account?.provider === "nodemailer" ? { ...user, picture: user.image } : { ...profile };
  return {
    email: (email ?? "").toLowerCase(),
    name: name ?? null,
    picture: picture ?? null,
  };
}
