import { addressIsProven } from "@/lib/google-oauth";

/**
 * Who may sign in to the console; the list of administrators is asked later.
 *
 * Google counts here only for a mailbox that it runs itself: gmail.com, or a
 * company's at Google, which it names in `hd`. Of any other address it knows who
 * had it on the day the Google account was made, and that may be years ago.
 */
export function maySignIn(
  signIn: Parameters<typeof addressIsProven>[0] & { profile?: { hd?: unknown } },
): boolean | string {
  const { account, profile } = signIn;
  if (
    account?.provider === "google" &&
    !profile?.hd &&
    !profile?.email?.toLowerCase().endsWith("@gmail.com")
  )
    return false;
  return addressIsProven(signIn);
}
