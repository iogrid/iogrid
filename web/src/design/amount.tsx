/** Amounts as people read them: at most two decimals, no zeros at the end, a real minus sign. */

/** One GRID, in the billionths that the server counts in. */
export const GRID = 1_000_000_000n;
const CENT = GRID / 100n;

/** "178", "24.2", "−0.5", "1,240". Rounded here and nowhere before. */
export function short(nano: bigint): string {
  const minus = nano < 0n;
  const cents = ((minus ? -nano : nano) + CENT / 2n) / CENT;
  const rest = String(cents % 100n).padStart(2, "0").replace(/0+$/, "");
  const whole = (cents / 100n).toLocaleString("en-US");
  return `${minus && cents > 0n ? "−" : ""}${whole}${rest ? `.${rest}` : ""}`;
}

/** With its sign: "+0.43", "−10.2". */
export const signed = (nano: bigint) => (nano > 0n ? `+${short(nano)}` : short(nano));

/** How many figures stand there, for the size of the large number. */
export const figures = (nano: bigint) => short(nano).replace(/\D/g, "").length;

/** A large number: what stands behind the point is small. */
export function Big({ nano }: { nano: bigint }) {
  const [whole, rest] = short(nano).split(".");
  return (
    <>
      {whole}
      {rest ? <span className="dec">.{rest}</span> : null}
    </>
  );
}
