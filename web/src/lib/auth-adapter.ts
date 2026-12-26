import { DrizzleAdapter } from "@auth/drizzle-adapter";
import type { Adapter, AdapterUser } from "next-auth/adapters";

import type { db as database } from "@/db/client";
import { accounts, sessions, users, verificationTokens } from "@/db/schema";
import { findByAddress } from "@/lib/find-by-address";
import { SignInRefused, signInAtIdentity } from "@/lib/identity";

/**
 * The website's own tables for NextAuth, with three differences from the stock
 * adapter: a person is only found by the address, a sign-in link is only used up
 * once identity-svc knows the person, and two first sign-ins of one person at the
 * same moment both succeed.
 */
export function signInAdapter(db: typeof database): Adapter {
  const base = findByAddress(
    DrizzleAdapter(db, {
      usersTable: users,
      accountsTable: accounts,
      sessionsTable: sessions,
      verificationTokensTable: verificationTokens,
    }),
  );

  const createUser = async (user: Omit<AdapterUser, "id">) => {
    const [created] = await db
      .insert(users)
      .values(user)
      .onConflictDoNothing({ target: users.email })
      .returning();
    return (created ?? (await base.getUserByEmail!(user.email))) as AdapterUser;
  };

  return {
    ...base,

    createUser: ({ id: _, ...user }) => createUser(user),

    async useVerificationToken(params) {
      const link = await base.useVerificationToken!(params);
      if (!link || link.expires.valueOf() < Date.now()) return link;
      const email = link.identifier;
      try {
        const user =
          (await base.getUserByEmail!(email)) ??
          (await createUser({ email, emailVerified: null }));
        await signInAtIdentity({ kind: "magic_link", email, webId: user.id });
      } catch (err) {
        // The link in the mail keeps working for the next attempt.
        await base.createVerificationToken!(link);
        // NextAuth would call every error of an adapter a fault. A no is asked for
        // again in `lib/auth.ts`, before there is a session, and shown as a no.
        if (!(err instanceof SignInRefused)) throw err;
      }
      return link;
    },
  };
}
