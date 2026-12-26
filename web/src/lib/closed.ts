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
      return "We cannot sign you in with this address: today ioGrid is open for invited people. Use the address of your invitation, or another way to sign in.";
    case "HiddenAddress":
      return "You have chosen to hide your mail address, so we cannot see that you are invited. Type the address of your invitation below, and sign in by mail.";
    case "MailNotSent":
      return "We could not send you a sign-in link. Look at the address once more. If it is right, ask us for a ready link.";
    default:
      return undefined;
  }
}
