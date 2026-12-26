/**
 * Amounts of the ledger cross the wire as whole numbers of 0.000000001 GRID, in
 * a string. They are never a `number` here: it would round them.
 */
const DECIMALS = 9;

/** "1000500000000" → "1,000.5 GRID" */
export const formatGrid = (units: string) => formatUnits(units, DECIMALS, "GRID");

/** The same for a token with other decimals. A balance can be below zero. */
export function formatUnits(units: string, decimals: number, token: string): string {
  if (units.startsWith("-")) return `-${formatUnits(units.slice(1), decimals, token)}`;
  const digits = units.padStart(decimals + 1, "0");
  const point = digits.length - decimals;
  const fraction = digits.slice(point).replace(/0+$/, "");
  return `${BigInt(digits.slice(0, point)).toLocaleString("en-US")}${fraction && `.${fraction}`} ${token}`;
}

/** "1000.5" → "1000500000000"; null for anything that is no amount above 0. */
export function parseGrid(text: string): string | null {
  const match = /^(\d{1,9})(?:\.(\d{1,9}))?$/.exec(text.trim());
  if (!match) return null;
  const units = BigInt(match[1] + (match[2] ?? "").padEnd(DECIMALS, "0"));
  return units > 0 ? units.toString() : null;
}
