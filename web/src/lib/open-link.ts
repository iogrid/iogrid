import { randomBytes } from "node:crypto";

import { isPlainAddress } from "@/lib/google-oauth";

/** Where a sign-in link leads, from a mail or ready-made (sign-in-link.cjs). */
export const LINK_PATH = "/api/auth/callback/nodemailer";

/**
 * Whether this request may use the link up: only the button on the page below, or
 * a program that posts by itself. Many read a link before the person does, a mail
 * scanner or the preview of a chat, and they read with GET. A page of somebody
 * else could post a link of its own, to sign the person in as another one. A
 * browser says where a request comes from; one from before 2023 only names the
 * website, in `Origin`, and a program names none.
 */
export function mayUseLink(request: Request): boolean {
  if (request.method !== "POST") return false;
  const from = request.headers.get("sec-fetch-site");
  if (from) return from === "none" || from === "same-origin";
  const origin = request.headers.get("origin");
  const host = request.headers.get("host");
  return !origin || origin === `https://${host}` || origin === `http://${host}`;
}

/**
 * The page behind a sign-in link: one button, which posts to the same address. It
 * is no page of the app, because the link is still good while it is shown: it
 * loads nothing, and no script reads its address. It does not say whether the
 * link is good either: only the button asks.
 */
export function linkPage(url: URL): Response {
  // Of two addresses in one link NextAuth takes the last. The page must name the same one, or
  // somebody could be signed in to the account of another person under her own name.
  const email = url.searchParams.getAll("email").at(-1) ?? "";
  const nonce = randomBytes(18).toString("base64");
  const who = isPlainAddress(email) ? ` as <strong>${escaped(email)}</strong>` : "";
  return new Response(
    `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex">
<title>Sign in to ioGrid</title>
<style nonce="${nonce}">
:root { color-scheme: light dark; --back: #fff; --text: #0a0a0a; --soft: #525252; }
@media (prefers-color-scheme: dark) { :root { --back: #0a0a0a; --text: #fafafa; --soft: #a3a3a3; } }
body { margin: 0; background: var(--back); color: var(--text); font: 1rem/1.5 system-ui, sans-serif; }
main { max-width: 28rem; margin: 0 auto; padding: 4rem 1.5rem; overflow-wrap: anywhere; }
h1 { margin: 0; font-size: 1.875rem; line-height: 1.2; }
button { width: 100%; min-height: 2.75rem; margin: 1rem 0; border: 0; border-radius: .375rem; background: var(--text); color: var(--back); font: inherit; font-weight: 500; cursor: pointer; }
button:focus-visible { outline: 3px solid #2563eb; outline-offset: 2px; }
small { color: var(--soft); font-size: .875rem; }
</style>
</head>
<body>
<main>
<h1>Sign in to ioGrid</h1>
<p>You sign in${who} on this device.</p>
<form method="post"><button type="submit">Sign in</button></form>
<small>The link works once. If this was not your idea, close this page.</small>
</main>
<script nonce="${nonce}">
let sent = false;
document.forms[0].addEventListener("submit", (e) => { if (sent) e.preventDefault(); sent = true; });
addEventListener("pageshow", () => { sent = false; });
</script>
</body>
</html>
`,
    {
      headers: {
        "content-type": "text/html; charset=utf-8",
        "cache-control": "no-store",
        "content-security-policy": `default-src 'none'; style-src 'nonce-${nonce}'; script-src 'nonce-${nonce}'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'`,
        // The button has to name this website, and nobody is to get the link: "no-referrer"
        // hides the first, and "same-origin" gives the second to the page after it.
        "referrer-policy": "strict-origin",
        "x-content-type-options": "nosniff",
      },
    },
  );
}

const escaped = (text: string) =>
  text.replace(/[&<>"']/g, (sign) => `&#${sign.charCodeAt(0)};`);
