/** How the page of the tokens says an amount of time and an amount of tokens. */
export const minutes = (n: number | bigint) => `${n.toLocaleString("en-US")} ${String(n) === "1" ? "minute" : "minutes"}`;

export const day = (iso: string) => new Date(iso).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });

/** What a minute is paid for: phones first, for most people come for them. */
export const USES = "an iPhone in your browser or of an iPhone build";

/** The same amount as often as the units say. */
export const times = (unit: string, units: number) => (BigInt(unit) * BigInt(units)).toString();
