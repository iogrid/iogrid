import type { Metadata } from "next";
import localFont from "next/font/local";
import { headers } from "next/headers";
import { HasSession } from "@/components/enter-button";
import { SiteProviders } from "@/components/site-providers";
import { ThemeProvider } from "@/components/theme-provider";
import { whoIsHere } from "@/lib/has-session";
import { countsVisits, siteUrl } from "@/lib/hosts";
import { OWNERS_ARE_PAID, TEST_MONEY } from "@/content/products";
import "./globals.css";

/**
 * Funnel Display for headings, numbers and buttons, Funnel Sans for everything else. The files lie
 * beside this one with their licence (OFL), so neither a build nor a visitor asks another server.
 * The letters with marks (Turkish, Polish ...) are files of their own, loaded where one is used:
 * they stand first in the list of names (`--fd`, `--fs` in src/styles/design-tokens.css) and only
 * answer for their own letters.
 */
const display = localFont({ src: "./fonts/funnel-display-latin.woff2", weight: "300 800", display: "swap", variable: "--font-display-file" });
const text = localFont({ src: "./fonts/funnel-sans-latin.woff2", weight: "300 800", display: "swap", variable: "--font-text-file" });
const displayMore = localFont({
  src: "./fonts/funnel-display-latin-ext.woff2",
  weight: "300 800",
  display: "swap",
  variable: "--font-display-more",
  preload: false,
  adjustFontFallback: false,
  declarations: [{ prop: "unicode-range", value: "U+0100-02BA, U+1E00-1E9F, U+1EF2-1EFF" }],
});
const textMore = localFont({
  src: "./fonts/funnel-sans-latin-ext.woff2",
  weight: "300 800",
  display: "swap",
  variable: "--font-text-more",
  preload: false,
  adjustFontFallback: false,
  declarations: [{ prop: "unicode-range", value: "U+0100-02BA, U+1E00-1E9F, U+1EF2-1EFF" }],
});
const fonts = [display, text, displayMore, textMore].map((font) => font.variable).join(" ");

// Every page is rendered when it is asked for, never at build time: pages show
// the addresses of this installation, and the image is built once for all.
export const dynamic = "force-dynamic";

export const generateMetadata = (): Metadata => ({
  metadataBase: new URL(siteUrl()),
  title: {
    default: "ioGrid: share your computer, use what others share",
    template: "%s — ioGrid",
  },
  description:
    `One network of people’s own computers. By invitation: an Android in your browser, an iPhone later, and app builds. They run on the Macs of people who earn with them. ${TEST_MONEY} A product of Manassa.`,
  applicationName: "ioGrid",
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
    siteName: "ioGrid",
    locale: "en_US",
    images: [{ url: "/og.png", width: 1200, height: 630, alt: "ioGrid" }],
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
        `By invitation, people open an Android in the browser, an iPhone later, and others earn with the Mac that it runs on. ${TEST_MONEY}`,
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
      name: "ioGrid",
      inLanguage: "en",
      publisher: { "@id": `${site}/#organization` },
    },
    {
      "@type": "SoftwareApplication",
      "@id": `${site}/#app`,
      name: "ioGrid",
      applicationCategory: "UtilitiesApplication",
      operatingSystem: "macOS, Windows, Linux",
      url: `${site}/install`,
      description:
        `By invitation: the program that connects a Mac, Linux or Windows machine. ${OWNERS_ARE_PAID}`,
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
  return (
    // `suppressHydrationWarning` is required by next-themes — the
    // provider mutates `<html class="...">` and `style.colorScheme`
    // before React hydrates so the first paint already matches the
    // resolved theme (system preference or persisted choice).
    <html lang="en" className={fonts} suppressHydrationWarning>
      <body className="min-h-screen bg-background text-foreground antialiased">
        {/* Umami web analytics (Manassa): cookie-free, served first-party at
            /_m (Traefik routes it to Umami; only iogrid.org has that route),
            and only while that runs: IOGRID_COUNTS_VISITS.
            Query strings are not recorded, so no token in an account or
            onboarding URL reaches the store, and neither is what stands
            behind a #: an install link that has lost its /b leads to /install.
            A plain deferred tag: next/script's ScriptProps lose `src` under
            this workspace's type resolution and fail the typecheck. */}
        {!nonce && countsVisits() && siteUrl() === "https://iogrid.org" && (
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
            <HasSession value={(await whoIsHere()) !== undefined}>
              <SiteProviders>{children}</SiteProviders>
            </HasSession>
          )}
        </ThemeProvider>
      </body>
    </html>
  );
}
