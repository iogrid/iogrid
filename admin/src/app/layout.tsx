import type { Metadata, Viewport } from "next";
import localFont from "next/font/local";
import { Toaster } from "sonner";
import "./globals.css";

/**
 * The two typefaces of ioGrid, as web/src/app/layout.tsx has them: Funnel Display for headings, numbers
 * and buttons, Funnel Sans for everything else. The files lie beside this one with their licence (OFL),
 * so neither a build nor a visitor asks another server. The letters with marks are files of their own,
 * loaded where one is used, and only answer for their own letters.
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

export const metadata: Metadata = {
  title: { default: "ioGrid inside", template: "%s, ioGrid inside" },
  description: "For the people who look after ioGrid.",
  // No search engine shows a page of the operators, and none learns an address from here.
  robots: {
    index: false,
    follow: false,
    nocache: true,
    googleBot: {
      index: false,
      follow: false,
      noimageindex: true,
    },
  },
};

/** The bar of a phone's browser has the colour of our head. */
export const viewport: Viewport = {
  themeColor: [
    { media: "(prefers-color-scheme: light)", color: "#0E1A1E" },
    { media: "(prefers-color-scheme: dark)", color: "#1B2C31" },
  ],
};

export default function RootLayout({ children }: { children: React.ReactNode }) {
  return (
    <html lang="en" className={fonts}>
      <body className="min-h-screen bg-paper text-ink antialiased">
        {children}
        <Toaster richColors closeButton theme="system" position="top-right" />
      </body>
    </html>
  );
}
