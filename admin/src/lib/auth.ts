import { DrizzleAdapter } from "@auth/drizzle-adapter";
import NextAuth from "next-auth";
import Credentials from "next-auth/providers/credentials";
import Nodemailer from "next-auth/providers/nodemailer";

import { authConfig } from "@/auth.config";
import { db } from "@/db/client";
import { accounts, sessions, users, verificationTokens } from "@/db/schema";
import { plainAddress } from "@/lib/address";
import { isAdminEmail } from "@/lib/admin-emails";
import { maySignIn } from "@/lib/admin-sign-in";
import { findByAddress } from "@/lib/find-by-address";
import { mailLink, withLinks } from "@/lib/link-mail";
import { mailServer } from "@/lib/mail-server";
import { organizationProviders } from "@/lib/organization";
import { CodeRefused, redeemCode } from "@/lib/sign-in-code";
import { mayMailLink } from "@/lib/sign-in-mail";

/** A code comes by mail as a link does, and proves the same. */
const asLink = <T extends { provider: string }>(account?: T | null) =>
  account?.provider === "code" ? { ...account, provider: "nodemailer" } : account;

const adapter = db
  ? withLinks(
      findByAddress(
        DrizzleAdapter(db, {
          usersTable: users,
          accountsTable: accounts,
          sessionsTable: sessions,
          verificationTokensTable: verificationTokens,
        }),
      ),
    )
  : undefined;

/**
 * iogrid admin identity — NextAuth.js v5 (node-only configuration).
 *
 * Extends the edge-safe `authConfig` with providers + the Postgres-
 * backed Drizzle adapter required by NextAuth's EmailProvider.
 *
 * Server Components, Server Actions, API routes, and the
 * `/api/auth/[...nextauth]` handler import from THIS module. The
 * `middleware.ts` file MUST NOT import from here — it imports from
 * `@/auth.config` instead, so nodemailer + pg are never pulled into
 * the edge bundle.
 */
export const { handlers, signIn, signOut, auth } = NextAuth({
  ...authConfig,
  adapter,
  providers: [
    ...authConfig.providers,
    ...organizationProviders(),
    Nodemailer({
      server: mailServer(),
      from: process.env.EMAIL_FROM,
      normalizeIdentifier: plainAddress,
      sendVerificationRequest: mailLink("console", isAdminEmail),
    }),
    // The code of a mail, typed in the browser that has asked for it (web/src/lib/auth.ts).
    Credentials({
      id: "code",
      credentials: { code: {} },
      async authorize({ code }) {
        const used = await redeemCode(String(code ?? ""));
        if ("problem" in used) throw new CodeRefused(used.problem);
        const { email } = used;
        if (!isAdminEmail(email)) throw new CodeRefused("stranger");
        return (await adapter!.getUserByEmail!(email)) ?? adapter!.createUser!({ id: "", email, emailVerified: new Date() });
      },
    }),
  ],
  callbacks: {
    ...authConfig.callbacks,
    // NextAuth asks before it makes and mails a link, whichever way somebody
    // asks for one, and then again when somebody signs in.
    signIn: ({ account, profile, email }) =>
      email?.verificationRequest
        ? mayMailLink(account!.providerAccountId, "console")
        : maySignIn({ account: asLink(account), profile }),
    jwt: (about) => authConfig.callbacks.jwt({ ...about, account: asLink(about.account) }),
  },
});
