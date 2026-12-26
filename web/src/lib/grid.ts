/**
 * Amounts of credit cross the wire as whole numbers of 0.000000001 GRID, in a string.
 * They are never a `number` here: it would round them.
 */
const DECIMALS = 9;

/** "1000500000000" → "1,000.5 GRID", "-500000000" → "−0.5 GRID" */
export function formatGrid(units: string): string {
  if (units.startsWith("-")) return `−${formatGrid(units.slice(1))}`;
  const digits = units.padStart(DECIMALS + 1, "0");
  const whole = BigInt(digits.slice(0, -DECIMALS)).toLocaleString("en-US");
  const fraction = digits.slice(-DECIMALS).replace(/0+$/, "");
  return `${whole}${fraction && `.${fraction}`} GRID`;
}

/** What came in or went out: "+10 GRID", "−0.5 GRID". */
export function formatChange(units: string): string {
  return units.startsWith("-") ? formatGrid(units) : `+${formatGrid(units)}`;
}

/** What somebody wrote, "1000.5", as the number that crosses the wire. Null: that is no amount. */
export function gridUnits(text: string): bigint | null {
  const [, whole, fraction = ""] = /^(\d{1,12})(?:\.(\d{1,9}))?$/.exec(text.trim()) ?? [];
  return whole === undefined ? null : BigInt(whole + fraction.padEnd(DECIMALS, "0"));
}

/** A price in the smallest unit of its currency: 80 → "$0.80". */
export function formatPrice(minor: number, currency: string): string {
  return (minor / 100).toLocaleString("en-US", { style: "currency", currency });
}
