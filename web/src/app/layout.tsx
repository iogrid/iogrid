import type { Metadata } from "next";
import localFont from "next/font/local";
import { Toaster } from "sonner";
import { SolanaWalletProvider } from "@/lib/solana/provider";
import { ThemeProvider } from "@/components/theme-provider";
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

export const metadata: Metadata = {
  title: "iogrid — Distributed compute mesh",
  description:
    "iogrid is a distributed compute mesh that turns idle machines into a shared, schedulable fleet.",
  publisher: "Manassa Technologies",
};

/** Structured data — ioGrid's parent organisation. */
const organization = {
  "@context": "https://schema.org",
  "@type": "Organization",
  name: "ioGrid",
  url: "https://iogrid.org",
  parentOrganization: {
    "@type": "Organization",
    name: "Manassa Technologies",
    url: "https://manassa.om",
  },
};

export default function RootLayout({
  children,
}: {
  children: React.ReactNode;
}) {
  return (
    // `suppressHydrationWarning` is required by next-themes — the
    // provider mutates `<html class="...">` and `style.colorScheme`
    // before React hydrates so the first paint already matches the
    // resolved theme (system preference or persisted choice).
    <html lang="en" className={inter.variable} suppressHydrationWarning>
      <body className="min-h-screen bg-background text-foreground antialiased">
        <script
          type="application/ld+json"
          dangerouslySetInnerHTML={{ __html: JSON.stringify(organization) }}
        />
        {/* ThemeProvider thinly wraps next-themes so we can centralise
            its config (class-based strategy, `system` default,
            enableSystem). The Toaster and Solana provider sit inside
            so toast surfaces + wallet modals pick up the current
            theme automatically. */}
        <ThemeProvider>
          {/* SolanaWalletProvider mounts ConnectionProvider +
              WalletProvider + WalletModalProvider so any client
              component — wallet-bind flow, balance widget, staking UI —
              can call `useWallet()` / `useConnection()` without
              re-wiring. Server Components inside still SSR; the
              wallet subtree only hydrates on the client. */}
          <SolanaWalletProvider>
            {children}
            {/* Sonner toast container — every mutation (block
                category, save schedule, create API key, ...) routes
                through `toast.*` so we can swap implementations
                without touching call sites. `theme="system"` lets
                Sonner follow the same `prefers-color-scheme` signal
                as the rest of the UI. */}
            <Toaster
              richColors
              closeButton
              position="top-right"
              theme="system"
            />
          </SolanaWalletProvider>
        </ThemeProvider>
      </body>
    </html>
  );
}
