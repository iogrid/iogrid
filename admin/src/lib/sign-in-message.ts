/**
 * What the sign-in page says for the `error` in its address: a type of NextAuth
 * or the one of the page itself, MailNotSent. web/ and admin/ have the same copy.
 */
export function signInMessage(error: string | undefined): string | undefined {
  switch (error) {
    case undefined:
      return undefined;
    case "Verification":
      return "This sign-in link was already used or is too old. Ask for a new one.";
    case "MailNotSent":
      return "We could not send you a sign-in link. Please check the address and try again in a few minutes.";
    case "AccessDenied":
    case "OAuthAccountNotLinked":
      return "We cannot sign you in with this Google account. Use a link by email instead.";
    default:
      return "The sign-in did not work. Please try again in a few minutes; you can open the link in the mail again.";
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
