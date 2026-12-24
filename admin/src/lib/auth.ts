import { DrizzleAdapter } from "@auth/drizzle-adapter";
import NextAuth from "next-auth";
import Nodemailer from "next-auth/providers/nodemailer";

import { authConfig } from "@/auth.config";
import { db } from "@/db/client";
import { accounts, sessions, users, verificationTokens } from "@/db/schema";
import { plainAddress } from "@/lib/address";
import { mailAdministrator } from "@/lib/admin-mail";
import { maySignIn } from "@/lib/admin-sign-in";
import { findByAddress } from "@/lib/find-by-address";
import { mailServer } from "@/lib/mail-server";
import { organizationProviders } from "@/lib/organization";
import { mayMailLink } from "@/lib/sign-in-mail";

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
  adapter: db
    ? findByAddress(
        DrizzleAdapter(db, {
          usersTable: users,
          accountsTable: accounts,
          sessionsTable: sessions,
          verificationTokensTable: verificationTokens,
        }),
      )
    : undefined,
  providers: [
    ...authConfig.providers,
    ...organizationProviders(),
    Nodemailer({
      server: mailServer(),
      from: process.env.EMAIL_FROM,
      normalizeIdentifier: plainAddress,
      sendVerificationRequest: mailAdministrator,
    }),
  ],
  callbacks: {
    ...authConfig.callbacks,
    // NextAuth asks before it makes and mails a link, whichever way somebody
    // asks for one, and then again when somebody signs in.
    signIn: ({ account, profile, email }) =>
      email?.verificationRequest
        ? mayMailLink(account!.providerAccountId, "console")
        : maySignIn({ account, profile }),
  },
});
