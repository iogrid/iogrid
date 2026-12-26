import type { NextAuthConfig } from "next-auth";
import type { JWT } from "next-auth/jwt";

import { authLogger } from "@/lib/auth-logger";

/**
 * A session carries the user's id of identity-svc (`src/lib/auth.ts`). Older
 * ones carry the id of the website's own table, which the other services may
 * not know: they end, and the person signs in once more.
 */
export function keepSession(token: JWT): JWT | null {
  return token.idp === "identity-svc" ? token : null;
}

/**
 * Edge-safe NextAuth configuration.
 *
 * This module is imported by `src/middleware.ts`, which Next.js compiles
 * for the **edge runtime**. The edge runtime does not implement Node's
 * `stream` / `setImmediate` APIs, so any transitive pull of `nodemailer`
 * (or anything that pulls `stream`) blows up at module-eval time with
 *   `TypeError: Cannot redefine property: __import_unsupported`
 *
 * Rule of thumb for this file:
 *   - The providers, the Drizzle adapter, and any node-only deps live in
 *     `src/lib/auth.ts` instead — that module is only ever evaluated by
 *     Server Components, Server Actions, API routes, and the
 *     `/api/auth/[...nextauth]` handler, all of which run in the Node.js
 *     runtime. The middleware only reads the session.
 *
 * See: https://authjs.dev/guides/edge-compatibility
 */
export const authConfig = {
  providers: [],
  logger: authLogger,
  session: { strategy: "jwt" },
  pages: {
    signIn: "/in",
    error: "/in",
    verifyRequest: "/in", // with "type=email" behind it
  },
  callbacks: {
    /**
     * Lightweight authorization check used by the middleware. We return
     * `true` if there's a session, otherwise `false` — the middleware
     * itself does the redirect-with-callbackUrl dance because it needs
     * access to the request's pathname.
     */
    authorized({ auth }) {
      return !!auth?.user;
    },
    jwt: ({ token }) => keepSession(token),
    async session({ session, token }) {
      if (token.uid && session.user) {
        const person = session.user as { id?: string; signedInAt?: unknown };
        person.id = token.uid as string;
        person.signedInAt = token.signedInAt;
      }
      // NextAuth names the end of a session that it would renew now. This one
      // is not renewed (`src/middleware.ts`): it ends when its token does.
      if (!token.exp) return session;
      return { ...session, expires: new Date(token.exp * 1000).toISOString() };
    },
  },
} satisfies NextAuthConfig;
