import NextAuth from "next-auth";
import {
  type NextFetchEvent,
  type NextRequest,
  NextResponse,
} from "next/server";

import { authConfig } from "@/auth.config";
import { isClosed } from "@/lib/closed";
import { buildUrl } from "@/lib/hosts";

/**
 * Edge-runtime middleware — protects the pages of whoever is signed in. The old addresses below
 * /provider, /customer and /onboard lead on to them before this runs (next.config.ts).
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

const PROTECTED_PREFIXES = ["/home", "/macs", "/phones", "/programs", "/balance", "/builds", "/you", "/phone", "/show", "/use", "/connect/app"];

/** What a phone in the browser is, what it takes to share a computer, and what that brings: everybody may read it before signing in. */
const OPEN = ["/phone", "/macs/new", "/macs/new/mac", "/macs/new/gets", "/macs/new/small"];

/**
 * The pages of the app. While the website is closed, somebody without a session gets to the door
 * from each of them; the public pages are unaffected. This only shows the way: who may sign in, and
 * whose session goes on, identity-svc decides (docs/adr/0010-invited-only.md).
 */
const APP_PREFIXES = [
  ...PROTECTED_PREFIXES,
  "/account",
];

/** Where Ping leads a buyer back to (docs/adr/0004-paying-for-builds.md, section 7). */
const BILLING = "/balance";

/** It has the code of a month of the VPN, which is as good as money: whoever reads it can use the month. */
const MONTH = "/balance/vpn";

/** It sends somebody without a session to the door by itself, with what went wrong before. */
const ACCOUNT = "/account";

const matches = (pathname: string, prefixes: string[]) =>
  prefixes.some((p) => pathname === p || pathname.startsWith(`${p}/`));

// The type of the second argument tells `auth` that this is a middleware.
const gate = auth(function gate(req, _event: NextFetchEvent) {
  const { pathname, search } = req.nextUrl;
  if (OPEN.includes(pathname)) return NextResponse.next();

  // He has paid on a device where he is not signed in. That page speaks of the payment, and the
  // same words come for every order, for we do not know who asks.
  if (!req.auth?.user && pathname === BILLING && req.nextUrl.searchParams.has("topup")) {
    const url = req.nextUrl.clone();
    url.pathname = "/payment";
    url.search = "";
    url.searchParams.set("callbackUrl", pathname + search);
    return NextResponse.redirect(url);
  }

  if (
    !req.auth?.user &&
    (matches(pathname, PROTECTED_PREFIXES) || (isClosed() && matches(pathname, APP_PREFIXES) && pathname !== ACCOUNT))
  ) {
    const url = req.nextUrl.clone();
    url.pathname = "/in";
    url.search = "";
    url.searchParams.set("to", pathname + search);
    return NextResponse.redirect(url);
  }

  return NextResponse.next();
});

/**
 * What a page may do that shows an app of somebody: a demo (ADR 0006), a phone of a customer
 * (ADR 0008), and an app for an iPhone (ADR 0005); and the one that connects a Mac. Visitors are strangers to us, and so is the app. The page has a secret, the
 * reference of the link or the keys to a machine. So it runs only our own scripts, which carry a
 * number that is new for each answer, and it speaks to build-gateway only. `own`: whoever has the
 * phone is signed in, so the page also asks this website. The page with the code of a month asks nobody else.
 */
function visitorPage(request: NextRequest, own = false): NextResponse {
  const nonce = btoa(String.fromCharCode(...crypto.getRandomValues(new Uint8Array(18))));
  const { origin, protocol, host } = new URL(buildUrl());
  const socket = own || request.nextUrl.pathname === "/demo" ? ` ${protocol === "https:" ? "wss" : "ws"}://${host}` : "";
  // `next dev` compiles in the browser, and puts styles into the page.
  const [evaluate, inline] =
    process.env.NODE_ENV === "development" ? [" 'unsafe-eval'", "'unsafe-inline'"] : ["", `'nonce-${nonce}'`];
  const policy = [
    "default-src 'none'",
    // Browsers that know 'strict-dynamic' leave out 'self'. It is for older ones.
    `script-src 'self' 'nonce-${nonce}' 'strict-dynamic'${evaluate}`,
    `style-src 'self' ${inline}`,
    "img-src 'self'",
    "font-src 'self'",
    "manifest-src 'self'",
    `connect-src ${request.nextUrl.pathname === MONTH ? "'self'" : `${own ? "'self' " : ""}${origin}${socket}`}`,
    "base-uri 'none'",
    "form-action 'none'",
    "frame-ancestors 'none'",
  ].join("; ");
  const headers = new Headers(request.headers);
  headers.set("content-security-policy", policy); // Next.js takes the number for its scripts from here
  headers.set("x-nonce", nonce); // src/app/layout.tsx
  const answer = NextResponse.next({ request: { headers } });
  answer.headers.set("content-security-policy", policy);
  answer.headers.set("referrer-policy", "no-referrer");
  answer.headers.set("x-content-type-options", "nosniff");
  // The page with all phones opens the window of one, and finds it again by its name.
  if (!own) answer.headers.set("cross-origin-opener-policy", "same-origin");
  answer.headers.set("permissions-policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()");
  return answer;
}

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
  const { pathname } = request.nextUrl;
  // Also what stands below /install/ by mistake: it can have a piece of a link in its address.
  if (pathname === "/demo" || pathname.startsWith("/install/")) return visitorPage(request);
  // It has the secret of a Mac behind the "#", and sends nobody to the sign-in by itself: only
  // the browser knows that part (ADR 0011).
  if (pathname === "/connect") return visitorPage(request, true);
  const answer = await gate(request, event);
  answer?.headers.delete("set-cookie");
  // Only for whoever is signed in; the others are on their way to do that. /connect/app gives a key away: it must
  // not stand in a frame of somebody else.
  if ((pathname.startsWith("/phone/") || pathname === "/connect/app" || pathname === MONTH) && answer?.headers.get("x-middleware-next"))
    return visitorPage(request, true);
  return answer;
}

export const config = {
  matcher: [
    "/home/:path*",
    "/macs/:path*",
    "/phones/:path*",
    "/programs/:path*",
    "/show/:path*",
    "/use/:path*",
    "/balance/:path*",
    "/builds/:path*",
    "/you/:path*",
    "/account/:path*",
    "/demo",
    "/connect",
    "/connect/app",
    "/phone/:path*",
    "/install/:path+",
  ],
};
