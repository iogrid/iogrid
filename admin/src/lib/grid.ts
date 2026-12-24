/**
 * Amounts of the ledger cross the wire as whole numbers of 0.000000001 GRID, in
 * a string. They are never a `number` here: it would round them.
 */
const DECIMALS = 9;

/** "1000500000000" → "1,000.5 GRID" */
export function formatGrid(units: string): string {
  const digits = units.padStart(DECIMALS + 1, "0");
  const whole = BigInt(digits.slice(0, -DECIMALS)).toLocaleString("en-US");
  const fraction = digits.slice(-DECIMALS).replace(/0+$/, "");
  return `${whole}${fraction && `.${fraction}`} GRID`;
}

/** "1000.5" → "1000500000000"; null for anything that is no amount above 0. */
export function parseGrid(text: string): string | null {
  const match = /^(\d{1,9})(?:\.(\d{1,9}))?$/.exec(text.trim());
  if (!match) return null;
  const units = BigInt(match[1] + (match[2] ?? "").padEnd(DECIMALS, "0"));
  return units > 0 ? units.toString() : null;
}
