import type { BrowserContext } from "@playwright/test";
import { encode } from "next-auth/jwt";

const COOKIE = "authjs.session-token";

/** Signs a user in by minting the session cookie the website would set. */
export async function signIn(
  context: BrowserContext,
  user: { id: string; email: string },
  more: object = {},
): Promise<void> {
  const value = await encode({
    token: {
      sub: user.id,
      uid: user.id,
      name: "Test User",
      email: user.email,
      idp: "identity-svc", // src/auth.config.ts takes no other session
      ...more,
    },
    // The default of playwright.config.ts.
    secret:
      process.env.AUTH_SECRET ??
      "ci-placeholder-auth-secret-do-not-use-in-prod",
    salt: COOKIE,
    maxAge: 60 * 60,
  });
  await context.addCookies([
    {
      name: COOKIE,
      value,
      domain: new URL(
        process.env.PLAYWRIGHT_BASE_URL ?? "http://localhost:3000",
      ).hostname,
      path: "/",
      httpOnly: true,
      secure: false,
      sameSite: "Lax",
    },
  ]);
}

/** The page connects a computer only in a browser on it. */
export const onAMac = (context: BrowserContext) => onA(context, "MacIntel");
export const onA = (context: BrowserContext, platform: string) =>
  context.addInitScript((platform) => Object.defineProperty(navigator, "platform", { get: () => platform, configurable: true }), platform);
