import { compactVerify, createRemoteJWKSet, type JWTVerifyGetKey, SignJWT } from "jose";
import { customFetch, type Profile } from "next-auth";
import type { Provider } from "next-auth/providers";
import Apple, { type AppleProfile } from "next-auth/providers/apple";
import Google from "next-auth/providers/google";

import type { AppleKeys, SignInKeys } from "@/lib/sign-in-keys";

const APPLE = "https://appleid.apple.com";

/** With what each of the two signs. Kept, and fetched again when a new key appears. */
const signedByGoogle = createRemoteJWKSet(new URL("https://www.googleapis.com/oauth2/v3/certs"));
const signedByApple = createRemoteJWKSet(new URL(`${APPLE}/auth/keys`));

/**
 * The calls of NextAuth to one of them, with an end to the waiting. NextAuth believes an ID
 * token because it has asked for it over TLS, and looks at who it is from, for whom, how old
 * it is and at the nonce, but not at the signature. Apple wants that looked at too, so it is,
 * for both.
 */
function calls(signedBy: JWTVerifyGetKey, call: typeof fetch = (input, init) => fetch(input, init)): typeof fetch {
  return async (input, init) => {
    const answer = await call(input, { ...init, signal: AbortSignal.timeout(10_000) });
    if (init?.body instanceof URLSearchParams && answer.ok) {
      const { id_token } = (await answer.clone().json()) as { id_token?: unknown };
      await compactVerify(String(id_token), signedBy, { algorithms: ["RS256"] });
    }
    return answer;
  };
}

/**
 * What Apple takes as our password: a word signed with our key. It is made for one call and
 * good for five minutes, so nobody has to renew one twice a year.
 */
export function appleSecret({ clientId, teamId, keyId, key }: AppleKeys): Promise<string> {
  return new SignJWT()
    .setProtectedHeader({ alg: "ES256", kid: keyId })
    .setIssuer(teamId)
    .setSubject(clientId)
    .setAudience(APPLE)
    .setIssuedAt()
    .setExpirationTime("5m")
    .sign(key);
}

function apple(keys: AppleKeys): Provider {
  const stock = Apple({
    clientId: keys.clientId,
    clientSecret: "made for each call",
    // One person may use every way to sign in. Safe because `signIn` in `lib/auth.ts` only
    // lets in an address that is verified.
    allowDangerousEmailAccountLinking: true,
  });
  const call = calls(signedByApple, stock[customFetch]);
  return {
    ...stock,
    profile: (profile) => ({
      id: profile.sub,
      email: profile.email,
      name: fromApple(profile).name,
      image: null,
    }),
    [customFetch]: async (input, init) => {
      if (init?.body instanceof URLSearchParams) init.body.set("client_secret", await appleSecret(keys));
      return call(input, init);
    },
  };
}

/** Google and Apple, each only while its keys are here. */
export function googleAndApple(keys: SignInKeys): Provider[] {
  const { clientId, clientSecret } = keys.google ?? {};
  return [
    ...(keys.google
      ? [
          {
            ...Google({ clientId, clientSecret, allowDangerousEmailAccountLinking: true }),
            [customFetch]: calls(signedByGoogle),
          },
        ]
      : []),
    ...(keys.apple ? [apple(keys.apple)] : []),
  ];
}

/**
 * Apple sends the person back with a form on its own page. A browser sends no cookie with it
 * that is `SameSite=Lax`, so the page where he wanted to go would be forgotten: its cookie has
 * to be `None`. NextAuth does the same with `state` and `nonce`, for a sign-in with Apple alone.
 * The cookie of the session stays as it is. It has a name of its own, because a browser may still
 * have the other one from before the keys came.
 */
export function cookiesForApple(keys: SignInKeys) {
  if (!keys.apple) return {};
  return {
    cookies: { callbackUrl: { name: "iogrid.callback-url", options: { sameSite: "none", secure: true } } },
  } as const;
}

/**
 * Whether Google can say whose address this is now. It can for the mailboxes that it runs:
 * gmail.com, or a company's at Google, which it names in `hd`. Of any other address it knows who
 * had it on the day the Google account was made, and that may be years ago:
 * https://developers.google.com/identity/gsi/web/guides/verify-google-id-token
 */
export function runsMailbox(profile?: Profile): boolean {
  return !!profile?.hd || /@(gmail|googlemail)\.com$/i.test(profile?.email ?? "");
}

const yes = (said: unknown) => said === true || said === "true";

/**
 * What Apple says about somebody, in the words of the others: its yes may come as text. The
 * name comes on the first sign-in only, and beside the token: the person could have typed it,
 * so it is good for a greeting and for nothing else.
 */
export function fromApple(profile?: Profile | AppleProfile) {
  const { email, email_verified, is_private_email, user } = (profile ?? {}) as Partial<AppleProfile>;
  const { firstName, lastName } = (user?.name ?? {}) as { firstName?: unknown; lastName?: unknown };
  const name = [firstName, lastName]
    .filter((part) => typeof part === "string")
    .join(" ")
    .replace(/[\p{C}\s]+/gu, " ")
    .trim();
  return {
    email,
    email_verified: yes(email_verified),
    /** He has chosen "Hide My Email": the address is one that Apple has made for us alone. */
    hidden: yes(is_private_email),
    name: [...name].slice(0, 100).join("") || null,
  };
}
