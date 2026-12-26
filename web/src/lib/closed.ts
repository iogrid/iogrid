/**
 * Whether this website is closed: then only the invited sign in
 * (docs/adr/0010-invited-only.md). Whatever is written into the setting closes
 * it, but for nothing and "false". For the middleware too, so without anything
 * of Node.
 */
export function isClosed(): boolean {
  return !["", "false"].includes(process.env.IOGRID_PRIVATE_BETA ?? "");
}

/** What the sign-in page says while the website is closed, where `signInMessage` names a way that does not help. */
export function closedMessage(error: string | undefined): string | undefined {
  switch (error) {
    case "AccessDenied":
      return "We cannot sign you in with this address: ioGrid is in private beta. Use the address of your invitation, or another way to sign in.";
    case "HiddenAddress":
      return "You have chosen to hide your email address, so we cannot see that you are invited. Please type the address that was invited below, and sign in with the mail that we send you.";
    case "MailNotSent":
      return "We could not send you a sign-in link. Please check the address. If it is right, ask us for a ready link.";
    default:
      return undefined;
  }
}
