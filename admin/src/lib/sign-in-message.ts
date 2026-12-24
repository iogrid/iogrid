/**
 * What the sign-in page says for the `error` in its address: a type of NextAuth
 * or one of our own, MailNotSent and AddressNotProven. web/ and admin/ have the
 * same copy.
 */
export function signInMessage(error: string | undefined): string | undefined {
  switch (error) {
    case undefined:
      return undefined;
    case "Verification":
      return "This sign-in link was already used or is too old. Ask for a new one.";
    case "MailNotSent":
      return "We could not send you a sign-in link. Please check the address and try again in a few minutes.";
    case "AddressNotProven":
      return "We cannot sign you in: your organization has not given us a verified email address of yours. Ask its administrator to check it, then sign in again.";
    case "AccessDenied":
    case "OAuthAccountNotLinked":
      return "We cannot sign you in with this account. Use another way to sign in, for example a link by email.";
    default:
      return "The sign-in did not work. Please try again in a few minutes. If you came from a link in a mail, you can open it again.";
  }
}

/**
 * Asks for a sign-in link and returns the page to go to. When there is none
 * (the address, the database, the mail server), NextAuth logs why, and either
 * throws or answers with an address of ours that has an `error` in it.
 */
export async function afterMail(
  callbackUrl: string,
  send: () => Promise<string>,
): Promise<string> {
  const url = await send().catch(() => "?error");
  return /[?&]error\b/.test(url)
    ? `/account?${new URLSearchParams({ callbackUrl, error: "MailNotSent" })}`
    : url;
}
