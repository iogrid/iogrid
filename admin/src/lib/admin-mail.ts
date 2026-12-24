import Nodemailer, { type NodemailerConfig } from "next-auth/providers/nodemailer";
import { after } from "next/server";
import { createTransport } from "nodemailer";

import { isAdminEmail } from "@/lib/admin-emails";
import { authLogger } from "@/lib/auth-logger";
import { countedMail } from "@/lib/sign-in-mail";

type Mail = Parameters<NodemailerConfig["sendVerificationRequest"]>[0];

/**
 * Mails a sign-in link, and only to an address on the list of administrators.
 * Everybody else gets the same page after the same time, so that nobody can ask
 * here who is on the list: the mail server is tried for every address, and the
 * mail leaves after the answer. What goes wrong then is in the log, and the mail
 * stays counted: only an administrator could get something back.
 */
export async function mailAdministrator(mail: Mail): Promise<void> {
  const { server } = mail.provider;
  try {
    await createTransport(server).verify();
  } catch (err) {
    await (await countedMail(mail.identifier, "console")).failed(false);
    throw err;
  }
  if (!isAdminEmail(mail.identifier)) return;
  after(async () => {
    try {
      await Nodemailer({ server, from: mail.provider.from }).sendVerificationRequest(mail);
    } catch (cause) {
      authLogger.error(new Error("a sign-in link did not reach the mail server", { cause }));
    }
  });
}
