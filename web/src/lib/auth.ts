import NextAuth, { type NextAuthConfig } from "next-auth";
import Credentials from "next-auth/providers/credentials";
import Nodemailer from "next-auth/providers/nodemailer";

import { authConfig, keepSession } from "@/auth.config";
import { db } from "@/db/client";
import { plainAddress } from "@/lib/address";
import { signInAdapter } from "@/lib/auth-adapter";
import { authLogger } from "@/lib/auth-logger";
import { isClosed } from "@/lib/closed";
import { cookiesForApple, fromApple, googleAndApple, runsMailbox } from "@/lib/google-apple";
import { addressIsProven, provenPerson } from "@/lib/google-oauth";
import { signInAtIdentity } from "@/lib/identity";
import { isInvited, whileInvited } from "@/lib/invited";
import { mailLink, withLinks } from "@/lib/link-mail";
import { mailServer } from "@/lib/mail-server";
import { organizationProviders } from "@/lib/organization";
import { CodeRefused, redeemCode } from "@/lib/sign-in-code";
import { type SignInKeys, signInKeys } from "@/lib/sign-in-keys";
import { mayMailLink } from "@/lib/sign-in-mail";

/** A code comes by mail as a link does, and proves the same. */
const asLink = (account?: { provider: string } | null) =>
  account?.provider === "code" ? { provider: "nodemailer" } : account;

/** Google and Apple have an id for the person that never changes. */
const byAccount = (account?: { provider: string } | null) =>
  account?.provider === "google" || account?.provider === "apple";

const adapter = db ? withLinks(signInAdapter(db)) : undefined;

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
 * own tables only serve NextAuth (links, and one row for each address). While the
 * website is closed, a session is good for an invited person only.
 *
 * The configuration is made for each request, because the keys of Google and
 * Apple may come while the website runs (`lib/sign-in-keys.ts`).
 */
export const { handlers, signIn, signOut, auth } = NextAuth(async () => configFor(await signInKeys()));

const configFor = (keys: SignInKeys): NextAuthConfig => ({
  ...authConfig,
  ...cookiesForApple(keys),
  adapter,
  providers: [
    ...googleAndApple(keys),
    ...organizationProviders(),
    Nodemailer({
      server: mailServer(),
      from: process.env.EMAIL_FROM,
      normalizeIdentifier: plainAddress,
      sendVerificationRequest: mailLink("website"),
    }),
    // The code of a mail, typed in the browser that has asked for it. It proves the
    // address as a link does, and all that follows is the same.
    Credentials({
      id: "code",
      credentials: { code: {} },
      async authorize({ code }) {
        const used = await redeemCode(String(code ?? ""));
        if ("problem" in used) throw new CodeRefused(used.problem);
        const { email } = used;
        return (await adapter!.getUserByEmail!(email)) ?? adapter!.createUser!({ id: "", email, emailVerified: new Date() });
      },
    }),
  ],
  callbacks: {
    ...authConfig.callbacks,
    // NextAuth asks before it makes and mails a link, whichever way somebody
    // asks for one, and then again when somebody signs in.
    async signIn({ account, profile, email }) {
      if (email?.verificationRequest) return mayMailLink(account!.providerAccountId, "website");
      const apple = account?.provider === "apple" ? fromApple(profile) : undefined;
      const proven = addressIsProven({ account: asLink(account), profile: apple ?? profile });
      if (proven !== true || !byAccount(account)) return proven;
      if (!apple && !runsMailbox(profile)) return "/account?error=AddressNotAtGoogle";
      if (!isClosed()) return true;
      // After a yes NextAuth writes down who this is, before identity-svc is asked in `jwt`. So
      // it is asked here too, or we would keep the name of a stranger. A link or a code goes to
      // the invited only.
      try {
        if (await isInvited((apple ?? profile)!.email!.toLowerCase())) return true;
      } catch (cause) {
        authLogger.error(new Error("identity-svc does not say who is invited", { cause }));
        return "/account?error=Configuration"; // as for any other fault of ours
      }
      // Nobody can have invited an address that Apple has made up for him, so he hears what helps.
      return apple?.hidden ? "/account?error=HiddenAddress" : false;
    },
    async jwt({ token, user, account, profile }) {
      if (!user || !account) return whileInvited(keepSession(token));
      const apple = account.provider === "apple" ? fromApple(profile) : undefined;
      const person = provenPerson({
        account: asLink(account),
        // Apple says the name once, so afterwards it is the one that we have.
        profile: apple ? { ...apple, name: apple.name ?? user.name, picture: user.image } : profile,
        user,
      });
      const uid = await signInAtIdentity({
        ...person,
        // An address that the organization's issuer has verified is as good as
        // one proven by a link: the same user, whichever way is used.
        kind: byAccount(account) ? (account.provider as "google" | "apple") : "magic_link",
        subject: byAccount(account) ? account.providerAccountId : undefined,
        webId: user.id,
      });
      if (apple?.name && !user.name) await adapter?.updateUser?.({ id: user.id!, name: apple.name });
      return {
        ...token,
        ...person,
        uid,
        idp: "identity-svc",
        // gateway-bff wants a proof of just now before money goes another way. A mail is one. The
        // others sign in whoever sits at a browser that is still signed in there.
        signedInAt: asLink(account)?.provider === "nodemailer" ? new Date().toISOString() : undefined,
      };
    },
  },
});
