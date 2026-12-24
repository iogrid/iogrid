import NextAuth from "next-auth";
import {
  type NextFetchEvent,
  type NextRequest,
  NextResponse,
} from "next/server";

import { authConfig } from "@/auth.config";

/**
 * Edge-runtime middleware — protects /provider, /customer and /onboard
 * (the user-facing protected surfaces).
 *
 * Imports the **edge-safe** `authConfig` (Google + JWT only). Importing
 * from `@/lib/auth` would transitively pull `nodemailer`, which uses
 * Node's `stream` module and crashes the edge runtime with
 *   `TypeError: Cannot redefine property: __import_unsupported`
 * on the first protected-route navigation. See #204.
 *
 * Admin surfaces now live in the independent admin/ app on
 * admin.iogrid.org (EPIC #422 Phase 1). web/ no longer carries /admin
 * routes or host-aware admin redirects — the host split is enforced
 * at the IngressRoute layer (admin.iogrid.org → admin Service,
 * iogrid.org → web Service) with separate cookie scopes per host. If
 * a stale link sends a user to /admin on web/, Next.js renders the
 * standard 404 — admin is not findable here.
 *
 * EPIC #422 Phase 3 dropped the app.iogrid.org subdomain entirely;
 * the product app moved to the apex (iogrid.org). app.iogrid.org now
 * 308-redirects to iogrid.org (path+query preserved) — see
 * `infra/k8s/traefik/ingressroute-app-redirect.yaml`.
 */
const { auth } = NextAuth(authConfig);

const PROTECTED_PREFIXES = ["/provider", "/customer", "/onboard"];

/**
 * Surfaces that need the control plane (identity-svc, gateway-bff, ...).
 * With IOGRID_PRIVATE_BETA=true on the Deployment they lead to /beta instead
 * of a sign-in that cannot succeed; the marketing pages are unaffected.
 */
const APP_PREFIXES = [
  ...PROTECTED_PREFIXES,
  "/account",
  "/welcome",
  "/vpn/upgrade",
];

const matches = (pathname: string, prefixes: string[]) =>
  prefixes.some((p) => pathname === p || pathname.startsWith(`${p}/`));

// The type of the second argument tells `auth` that this is a middleware.
const gate = auth(function gate(req, _event: NextFetchEvent) {
  const { pathname, search } = req.nextUrl;

  if (
    process.env.IOGRID_PRIVATE_BETA === "true" &&
    matches(pathname, APP_PREFIXES)
  ) {
    const url = req.nextUrl.clone();
    url.pathname = "/beta";
    url.search = "";
    return NextResponse.redirect(url);
  }

  const isProtected = matches(pathname, PROTECTED_PREFIXES);

  if (!isProtected) {
    return NextResponse.next();
  }

  if (!req.auth?.user) {
    const url = req.nextUrl.clone();
    url.pathname = "/account";
    url.search = "";
    url.searchParams.set("callbackUrl", pathname + search);
    return NextResponse.redirect(url);
  }

  return NextResponse.next();
});

/**
 * Reads the session and never writes it: only a sign-in gives one, for 30 days.
 * `auth` would renew the cookie with each answer. Then a link that was loaded
 * in advance, or a slow page in another tab, could bring a session with it
 * after the person has signed out.
 */
export default async function middleware(
  request: NextRequest,
  event: NextFetchEvent,
) {
  const answer = await gate(request, event);
  answer?.headers.delete("set-cookie");
  return answer;
}

export const config = {
  matcher: [
    "/provider/:path*",
    "/customer/:path*",
    "/account/:path*",
    "/onboard/:path*",
    "/welcome/:path*",
    "/vpn/upgrade/:path*",
  ],
};
