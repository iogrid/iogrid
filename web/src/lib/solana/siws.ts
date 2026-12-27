/**
 * Encode a wallet-adapter signMessage() result (Uint8Array) into the
 * base58 string the server expects. Inlined to avoid pulling `bs58`
 * as a top-level dep — wallet-adapter signs locally so the bundle
 * impact would be a transitive duplication.
 *
 * Reference: https://datatracker.ietf.org/doc/html/draft-msporny-base58-01
 */
const BASE58_ALPHABET =
  "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz";

export function encodeSignature(sig: Uint8Array): string {
  if (sig.length === 0) return "";
  // Count leading zero bytes — each becomes a leading "1".
  let zeroes = 0;
  while (zeroes < sig.length && sig[zeroes] === 0) zeroes += 1;

  // Convert big-endian bytes to base-58 digits.
  const digits: number[] = [];
  for (let i = zeroes; i < sig.length; i += 1) {
    let carry = sig[i];
    for (let j = 0; j < digits.length; j += 1) {
      carry += digits[j] << 8;
      digits[j] = carry % 58;
      carry = Math.floor(carry / 58);
    }
    while (carry > 0) {
      digits.push(carry % 58);
      carry = Math.floor(carry / 58);
    }
  }

  let out = "";
  for (let i = 0; i < zeroes; i += 1) out += BASE58_ALPHABET[0];
  for (let i = digits.length - 1; i >= 0; i -= 1) out += BASE58_ALPHABET[digits[i]];
  return out;
}
