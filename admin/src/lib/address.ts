import { isPlainAddress } from "@/lib/google-oauth";

/**
 * The address a sign-in link goes to, which is also the one the person is then
 * signed in with. So it must mean the same to the mail server, to this app and
 * to identity-svc: only one plain address is taken, in small letters and in the
 * Unicode form that NextAuth gives one too. web/ and admin/ have the same copy.
 */
export function plainAddress(typed: string): string {
  const address = (typed ?? "").trim().normalize("NFKC").toLowerCase();
  if (!isPlainAddress(address)) {
    throw new Error("this is not one plain e-mail address");
  }
  return address;
}
