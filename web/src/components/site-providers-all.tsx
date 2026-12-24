"use client";

import * as React from "react";
import { Toaster } from "sonner";

import { SolanaWalletProvider } from "@/lib/solana/provider";

/**
 * SolanaWalletProvider mounts ConnectionProvider + WalletProvider + WalletModalProvider so
 * any client component — wallet-bind flow, balance widget — can call `useWallet()` /
 * `useConnection()` without re-wiring. Server Components inside still SSR; the wallet
 * subtree only hydrates on the client.
 *
 * Sonner toast container — every mutation (block category, save schedule, create API key,
 * ...) routes through `toast.*` so we can swap implementations without touching call sites.
 * `theme="system"` lets Sonner follow the same `prefers-color-scheme` signal as the rest of
 * the UI.
 */
export default function AllSiteProviders({ children }: { children: React.ReactNode }) {
  return (
    <SolanaWalletProvider>
      {children}
      <Toaster richColors closeButton position="top-right" theme="system" />
    </SolanaWalletProvider>
  );
}
