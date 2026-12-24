import type { Adapter } from "next-auth/adapters";

/**
 * Lets a sign-in find its person in NextAuth's tables by the address that it has
 * proven, and by nothing else: one address, one row. web/ and admin/ have the
 * same copy.
 *
 * NextAuth has two more ways, and both lead to the row of another address. It
 * gives a new account to whoever is signed in in this browser, and it remembers
 * for whom an account was first used, although the account may have another
 * address now. Neither is needed: `addressIsProven` lets nobody in without a
 * proven address. So nothing about an account is stored either.
 */
export function findByAddress(adapter: Adapter): Adapter {
  return {
    ...adapter,
    getUser: async () => null,
    getUserByAccount: async () => null,
    linkAccount: async () => {},
  };
}
