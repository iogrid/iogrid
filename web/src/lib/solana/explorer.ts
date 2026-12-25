/** A transaction on the public explorer; `network` is the one the ledger names. */
export function transactionUrl(signature: string, network: string): string {
  const query = new URLSearchParams({ cluster: network });
  return `https://explorer.solana.com/tx/${encodeURIComponent(signature)}?${query}`;
}
