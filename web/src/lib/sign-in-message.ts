/**
 * What the sign-in page says for the `error` in its address: a type of NextAuth
 * or one of our own, MailNotSent, TooManyLinks, AddressNotProven and
 * AddressNotAtGoogle. web/ and admin/ have the same copy.
 */
export function signInMessage(error: string | undefined): string | undefined {
  switch (error) {
    case undefined:
      return undefined;
    case "SignedOut":
      return "You were signed out. Your GRID are safe.";
    case "Verification":
      return "This sign-in link was already used or is too old. Ask for a new one.";
    case "MailNotSent":
      return "We could not send you a sign-in link. That can be our fault: if the address is right, try again in a few minutes.";
    case "TooManyLinks":
      return "Too many sign-in links were asked for, so we have not sent another one. Please try again in an hour. If you have a link in a mail, it still works.";
    case "AddressNotProven":
      return "We cannot sign you in: your organization has not given us a verified email address of yours. Ask its administrator to check it, then sign in again.";
    case "AddressNotAtGoogle":
      return "Google does not run this mailbox, so it cannot tell us that the address is still yours. Please type it below, and sign in with the mail that we send you.";
    case "AccessDenied":
    case "OAuthAccountNotLinked":
      return "We cannot sign you in with this account. Use another way to sign in, for example a link by email.";
    default:
      return "The sign-in did not work. Please try again in a few minutes. If you came from a link in a mail, you can open it again.";
  }
}

/**
 * Asks for a sign-in link and returns the page to go to. When there is none
 * (the address, the database, the mail server, a limit), NextAuth logs why, and
 * either throws or answers with an address of ours that has an `error` in it.
 */
export async function afterMail(
  callbackUrl: string,
  send: () => Promise<string>,
): Promise<string> {
  const url = await send().catch(() => "?error");
  if (!/[?&]error\b/.test(url)) return url;
  const error = /[?&]error=TooManyLinks\b/.test(url) ? "TooManyLinks" : "MailNotSent";
  return `/account?${new URLSearchParams({ callbackUrl, error })}`;
}
