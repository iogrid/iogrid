import NextAuth from "next-auth";
import Google from "next-auth/providers/google";
import Nodemailer from "next-auth/providers/nodemailer";

import { authConfig, keepSession } from "@/auth.config";
import { db } from "@/db/client";
import { plainAddress } from "@/lib/address";
import { signInAdapter } from "@/lib/auth-adapter";
import { addressIsProven } from "@/lib/google-oauth";
import { signInAtIdentity } from "@/lib/identity";
import { mailServer } from "@/lib/mail-server";

/**
 * iogrid identity — NextAuth.js v5 (node-only configuration).
 *
 * This module extends the edge-safe `authConfig` with providers + the
 * Postgres-backed Drizzle adapter required by NextAuth's EmailProvider
 * (it stores one-time verification tokens in the DB until the user
 * clicks the magic-link).
 *
 * Server Components, Server Actions, API routes, and the
 * `/api/auth/[...nextauth]` handler import from THIS module. The
 * `middleware.ts` file MUST NOT import from here — it imports from
 * `@/auth.config` instead, so that nodemailer + pg are never pulled
 * into the edge bundle.
 *
 * See `src/auth.config.ts` for the architecture rationale.
 *
 * Who a person is, is decided by identity-svc: every sign-in asks it for the
 * user (`lib/identity.ts`), and its id is the one in the session. The website's
 * own tables only serve NextAuth (links, linked Google accounts).
 */
export const { handlers, signIn, signOut, auth } = NextAuth({
  ...authConfig,
  adapter: db ? signInAdapter(db) : undefined,
  providers: [
    Google({
      clientId: process.env.GOOGLE_CLIENT_ID,
      clientSecret: process.env.GOOGLE_CLIENT_SECRET,
      // One person may use both ways to sign in. Safe because `signIn` below
      // only lets in an address that Google has verified.
      allowDangerousEmailAccountLinking: true,
    }),
    Nodemailer({
      server: mailServer(),
      from: process.env.EMAIL_FROM,
      normalizeIdentifier: plainAddress,
    }),
  ],
  callbacks: {
    ...authConfig.callbacks,
    signIn: addressIsProven,
    async jwt({ token, user, account, profile }) {
      if (!user || !account) return keepSession(token);
      const google = account.provider === "google";
      const email = ((google ? profile?.email : user.email) ?? "").toLowerCase();
      token.uid = await signInAtIdentity({
        kind: google ? "google" : "magic_link",
        email,
        subject: google ? account.providerAccountId : undefined,
        name: user.name,
        picture: user.image,
        // Signing in with Google while signed in with another address: the
        // row in the website's table is then the one of that address.
        webId: user.email === email ? user.id : undefined,
      });
      token.email = email;
      token.idp = "identity-svc";
      return token;
    },
  },
});
