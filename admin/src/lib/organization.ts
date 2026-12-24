import { customFetch, type Profile } from "next-auth";
import type { OIDCConfig } from "next-auth/providers";

/**
 * Sign-in at the installation's own OpenID Connect issuer, for example the
 * Keycloak of the platform. web/ and admin/ have the same copy. The settings
 * are all there or none: `settings-from-files.cjs` refuses the rest.
 *
 * This one issuer is trusted for every address that it calls verified: who has
 * the address there has the account of the address here
 * (docs/RUNBOOKS.md §5, "Sign-in at the organization's own issuer").
 */
export function organizationProviders(): OIDCConfig<Profile>[] {
  if (!process.env.IOGRID_OIDC_ISSUER) return [];
  return [
    {
      // Part of the return address that is registered at the issuer:
      // /api/auth/callback/organization. Never change it.
      id: "organization",
      name: organizationButton()!,
      type: "oidc",
      issuer: process.env.IOGRID_OIDC_ISSUER,
      clientId: process.env.IOGRID_OIDC_CLIENT_ID,
      clientSecret: process.env.IOGRID_OIDC_CLIENT_SECRET,
      checks: ["pkce", "state", "nonce"],
      // Safe because `addressIsProven` lets in no address that the issuer has
      // not verified.
      allowDangerousEmailAccountLinking: true,
      // NextAuth believes an ID token because it comes from the issuer itself,
      // and does not check the signature. OpenID Connect allows that over TLS
      // only (Core 3.1.3.7), and NextAuth would also take a plain address.
      [customFetch]: async (input, init) => {
        const address = input instanceof Request ? input.url : String(input);
        if (!address.startsWith("https://")) {
          throw new Error("the issuer names an address without TLS");
        }
        // An issuer that takes the call and says nothing must not keep the
        // person waiting. Counts until the answer is read to its end.
        return fetch(input, { ...init, signal: AbortSignal.timeout(10_000) });
      },
    },
  ];
}

/** The text on the button; none without an issuer. For the server only. */
export function organizationButton(): string | undefined {
  if (!process.env.IOGRID_OIDC_ISSUER) return undefined;
  return process.env.IOGRID_OIDC_NAME || "Sign in with your organization";
}
