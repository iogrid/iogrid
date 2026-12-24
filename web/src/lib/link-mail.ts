import Nodemailer, { type NodemailerConfig } from "next-auth/providers/nodemailer";
import { after } from "next/server";
import { createTransport } from "nodemailer";

import { authLogger } from "@/lib/auth-logger";
import { countedMail } from "@/lib/sign-in-mail";

type Mail = Parameters<NodemailerConfig["sendVerificationRequest"]>[0];

/**
 * Mails a sign-in link once the person has the answer. Whether it may leave can
 * depend on whether the address has an account, and nobody who asks may see that,
 * also not in the time. Only a mail server that is away shows, and it does for
 * every address. What goes wrong later is in the log.
 */
export async function mailLink(mail: Mail): Promise<void> {
  const { server, from } = mail.provider;
  const counted = await countedMail(mail.identifier, "website");
  try {
    await createTransport(server).verify();
  } catch (err) {
    await counted.failed(false);
    throw err;
  }
  after(async () => {
    if (!(await counted.leaves())) return;
    try {
      await Nodemailer({ server, from }).sendVerificationRequest(mail);
    } catch (cause) {
      authLogger.error(new Error("a sign-in link did not reach the mail server", { cause }));
      await counted.failed(true);
    }
  });
}
