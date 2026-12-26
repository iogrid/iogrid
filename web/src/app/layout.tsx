import type { Metadata } from "next";
import localFont from "next/font/local";
import { cookies, headers } from "next/headers";
import { HasSession } from "@/components/enter-button";
import { SiteProviders } from "@/components/site-providers";
import { ThemeProvider } from "@/components/theme-provider";
import { siteUrl } from "@/lib/hosts";
import { OWNERS_ARE_PAID } from "@/content/products";
import "./globals.css";

/**
 * Single sans typeface for the entire surface — Inter, VENDORED as a local
 * woff2 (next/font/local) so the build makes ZERO calls to
 * fonts.googleapis.com. Previously used next/font/google, which fetches the
 * font at BUILD time and flaked the CI Docker build whenever Google Fonts was
 * unreachable/rate-limited (#649 — broke #644/#643 deploys). The variable
 * form gives the full 100-900 weight range; exposed as the `--font-inter` CSS
 * variable so the L1 `--font-sans` token can prefer Inter and fall back to
 * system-ui otherwise.
 */
const inter = localFont({
  src: "./fonts/InterVariable.woff2",
  display: "swap",
  variable: "--font-inter",
});

// Every page is rendered when it is asked for, never at build time: pages show
// the addresses of this installation, and the image is built once for all.
export const dynamic = "force-dynamic";

export const generateMetadata = (): Metadata => ({
  metadataBase: new URL(siteUrl()),
  title: {
    default: "iogrid — Distributed compute mesh",
    template: "%s — iogrid",
  },
  description:
    "By invitation: your app on a phone in your browser and iOS builds on real Macs. The Macs belong to people who share them. A product of Manassa.",
  applicationName: "iogrid",
  publisher: "Manassa Technologies",
  icons: {
    icon: [
      { url: "/favicon.ico", sizes: "48x48" },
      { url: "/icon.svg", type: "image/svg+xml" },
    ],
    apple: "/logo.png",
  },
  openGraph: {
    type: "website",
    siteName: "iogrid",
    locale: "en_US",
    images: [{ url: "/og.png", width: 1200, height: 630, alt: "iogrid — idle machines, turned into a shared compute fleet" }],
  },
  twitter: {
    card: "summary_large_image",
    images: ["/og.png"],
  },
});

/**
 * Structured data — one graph. Manassa (the parent company) is referenced by
 * the @id its own site uses, so search engines and AI assistants join them.
 */
const structuredData = (site: string) => ({
  "@context": "https://schema.org",
  "@graph": [
    {
      "@type": "Organization",
      "@id": `${site}/#organization`,
      name: "ioGrid",
      alternateName: "iogrid",
      url: site,
      logo: { "@type": "ImageObject", url: `${site}/logo.png`, width: 512, height: 512 },
      description:
        "A distributed compute and bandwidth mesh that turns idle machines into a shared, schedulable fleet.",
      sameAs: ["https://github.com/iogrid"],
      parentOrganization: {
        "@type": "Organization",
        "@id": "https://manassa.om/#organization",
        name: "Manassa",
        legalName: "Manassa Technologies LLC",
        url: "https://manassa.om",
      },
    },
    {
      "@type": "WebSite",
      "@id": `${site}/#website`,
      url: site,
      name: "iogrid",
      inLanguage: "en",
      publisher: { "@id": `${site}/#organization` },
    },
    {
      "@type": "SoftwareApplication",
      "@id": `${site}/#app`,
      name: "iogrid",
      applicationCategory: "UtilitiesApplication",
      operatingSystem: "macOS, Windows, Linux",
      url: `${site}/install`,
      description:
        `Provider program: share the bandwidth of a Mac, Linux or Windows machine. ${OWNERS_ARE_PAID}`,
      offers: { "@type": "Offer", price: 0, priceCurrency: "USD" },
      publisher: { "@id": `${site}/#organization` },
    },
  ],
});

export default async function RootLayout({
  children,
}: {
  children: React.ReactNode;
}) {
  // Only the pages for whoever has a link have it (src/middleware.ts). Their policy is strict,
  // and nothing runs there that they do not need: no statistics, no wallet, no toasts.
  const nonce = (await headers()).get("x-nonce") ?? undefined;
  const hasSession = (await cookies()).getAll().some(({ name }) => /^(__Secure-)?authjs\.session-token/.test(name));
  return (
    // `suppressHydrationWarning` is required by next-themes — the
    // provider mutates `<html class="...">` and `style.colorScheme`
    // before React hydrates so the first paint already matches the
    // resolved theme (system preference or persisted choice).
    <html lang="en" className={inter.variable} suppressHydrationWarning>
      <body className="min-h-screen bg-background text-foreground antialiased">
        {/* Umami web analytics (Manassa): cookie-free, served first-party at
            /_m (Traefik routes it to Umami; only iogrid.org has that route).
            Query strings are not recorded, so no token in an account or
            onboarding URL reaches the store, and neither is what stands
            behind a #: an install link that has lost its /b leads to /install.
            A plain deferred tag: next/script's ScriptProps lose `src` under
            this workspace's type resolution and fail the typecheck. */}
        {!nonce && siteUrl() === "https://iogrid.org" && (
          <script
            defer
            src="/_m/script.js"
            data-website-id="e4ca1a15-85b0-446e-b3ad-4c0151d07212"
            data-domains="iogrid.org"
            data-exclude-search="true"
            data-exclude-hash="true"
          />
        )}
        {!nonce && (
          <script
            type="application/ld+json"
            dangerouslySetInnerHTML={{ __html: JSON.stringify(structuredData(siteUrl())) }}
          />
        )}
        {/* ThemeProvider thinly wraps next-themes so we can centralise
            its config (class-based strategy, `system` default,
            enableSystem). The Toaster and Solana provider sit inside
            so toast surfaces + wallet modals pick up the current
            theme automatically. */}
        <ThemeProvider nonce={nonce}>
          {nonce ? (
            children
          ) : (
            <HasSession value={hasSession}>
              <SiteProviders>{children}</SiteProviders>
            </HasSession>
          )}
        </ThemeProvider>
      </body>
    </html>
  );
}
