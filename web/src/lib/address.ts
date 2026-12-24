/**
 * The address a sign-in link goes to, which is also the one the person is then
 * signed in with. So it must mean the same to the mail server, to this website
 * and to identity-svc: only one plain address is taken, without white space,
 * control characters, quotes or a second part.
 */
export function plainAddress(typed: string): string {
  const address = (typed ?? "").trim().toLowerCase();
  if (!/^[^\s\p{C}@"(),:;<>[\]\\]+@[^\s\p{C}@"(),:;<>[\]\\]+$/u.test(address)) {
    throw new Error("this is not one plain e-mail address");
  }
  return address;
}
