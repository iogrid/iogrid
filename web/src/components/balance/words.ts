import { formatPrice } from "@/lib/grid";
import { clock } from "@/lib/phones";

/** What a price is: 800 of the dollar is "8.00 dollars". */
export function dollars(minor: number, currency: string): string {
  if (currency.toUpperCase() !== "USD") return formatPrice(minor, currency);
  return `${(minor / 100).toLocaleString("en-US", { minimumFractionDigits: 2, maximumFractionDigits: 2 })} dollars`;
}

/** What an amount costs at the price of today, in the smallest unit of the currency. Null: nobody can say it. */
export function worth(nano: bigint, shop: { unit: string; unit_price: number } | null): number | null {
  const unit = BigInt(shop?.unit || 0);
  if (!shop || unit <= 0n || nano <= 0n) return null;
  return Number((nano * BigInt(shop.unit_price)) / unit);
}

/** "one phone", "2 phones" */
export const many = (n: number, one: string) => (n === 1 ? `one ${one}` : `${n.toLocaleString("en-US")} ${one}s`);

const midnight = (at: Date) => new Date(at.getFullYear(), at.getMonth(), at.getDate()).getTime();

/** "Today", "Yesterday" or "24 December"; with its year only when that is another one. */
export function dayOf(iso: string, now = new Date()): string {
  const at = new Date(iso);
  const ago = Math.round((midnight(now) - midnight(at)) / 86_400_000);
  if (ago === 0) return "Today";
  if (ago === 1) return "Yesterday";
  const year = at.getFullYear() === now.getFullYear() ? undefined : "numeric";
  return at.toLocaleDateString("en-GB", { day: "numeric", month: "long", year });
}

/** "Today, 14:26" */
export const whenOf = (iso: string, now?: Date) => `${dayOf(iso, now)}, ${clock(iso)}`;

/** "December", or "December 2025" when it is not this year's. */
export function monthOf(iso: string, now = new Date()): string {
  const at = new Date(iso);
  const year = at.getFullYear() === now.getFullYear() ? undefined : "numeric";
  return at.toLocaleDateString("en-GB", { month: "long", year });
}
