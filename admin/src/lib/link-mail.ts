import type { Adapter } from "next-auth/adapters";
import Nodemailer, { type NodemailerConfig } from "next-auth/providers/nodemailer";
import { after } from "next/server";
import { createTransport } from "nodemailer";

import { authLogger } from "@/lib/auth-logger";
import { countedMail, type Place, seconds } from "@/lib/sign-in-mail";

type Mail = Parameters<NodemailerConfig["sendVerificationRequest"]>[0];

/**
 * Mails a sign-in link once the person has the answer: whether it may leave can
 * depend on who has an account, or is on `list`, and nobody who asks may see that,
 * also not in the time. Only a mail server that is away shows, and it does for
 * every address. What goes wrong later is in the log. web/ and admin/ have the
 * same copy.
 *
 * What identity-svc has counted leaves, or is given back, also when the person
 * goes away before the answer or the pod is told to end. That is why `after` gets
 * a promise, which Next.js always waits for: a function would run only once the
 * answer has arrived. With the question in `mayMailLink` all of it takes less than
 * the 30 seconds that a pod has to end.
 */
export function mailLink(place: Place, list?: (email: string) => boolean) {
  return async (mail: Mail): Promise<void> => {
    const written = isWritten(mail.expires);
    const counted = await countedMail(mail.identifier, place);
    const { server, from } = mail.provider;
    const thereIsAServer = within(8_000, createTransport(server).verify());
    const send = async () => {
      if (!(await written)) throw new Error("the link is not in the database");
      if (!(await counted.leaves())) return;
      await Nodemailer({ server, from }).sendVerificationRequest(mail);
    };
    const later = async () => {
      try {
        await thereIsAServer;
        await seconds(1); // the answer is given meanwhile
        if (!list || list(mail.identifier)) await within(9_000, send());
      } catch (cause) {
        authLogger.error(new Error("a sign-in link was not sent", { cause }));
        await counted.failed();
      }
    };
    after(later());
    await thereIsAServer;
  };
}

/** Links on their way into the database. NextAuth gives both sides the same Date. */
const links = new WeakMap<Date, (written: boolean) => void>();

function isWritten(expires: Date): Promise<boolean> {
  return new Promise((resolve) => links.set(expires, resolve));
}

/**
 * NextAuth mails a link and writes it down at the same time. This adapter says
 * when it is written down, because no other link works.
 */
export function withLinks(adapter: Adapter): Adapter {
  return {
    ...adapter,
    async createVerificationToken(link) {
      const written = links.get(link.expires);
      try {
        const token = await adapter.createVerificationToken!(link);
        written?.(true);
        return token;
      } catch (err) {
        written?.(false);
        throw err;
      }
    },
  };
}

function within<T>(ms: number, work: Promise<T>): Promise<T> {
  let timer: NodeJS.Timeout;
  const late = new Promise<never>((_, reject) => {
    timer = setTimeout(() => reject(new Error(`not done after ${ms / 1_000} seconds`)), ms);
  });
  return Promise.race([work, late]).finally(() => clearTimeout(timer));
}
