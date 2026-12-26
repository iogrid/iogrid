/**
 * The Solana node that the wallet adapter is given, baked in at build time. No page asks it
 * for anything today: what an owner earned and was paid the ledger says (ADR 0009).
 */
export const SOLANA_RPC_URL: string =
  process.env.NEXT_PUBLIC_SOLANA_RPC_URL ?? "https://api.mainnet-beta.solana.com";
