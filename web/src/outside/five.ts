import { SERVICES, type ServiceKey } from "@/lib/services";

/** The order of the public page, everywhere on it: first what any computer can do. Home begins with what runs. */
const ORDER: readonly ServiceKey[] = ["computers", "models", "vpn", "phones", "builds"];
export const FIVE = ORDER.map((key) => SERVICES.find((s) => s.key === key)!);

/** A name inside a sentence: "app builds", but "AI models" and "VPN". */
const inside = (name: string) => (/^[A-Z][a-z]/.test(name) ? name[0]!.toLowerCase() + name.slice(1) : name);

/** What of the five runs, in one sentence: "Phones and app builds run today." */
export function runToday(): string {
  const [first = "Nothing", ...rest] = FIVE.filter((s) => s.runs).map((s) => s.name);
  const last = rest.pop();
  return `${[first, ...rest.map(inside)].join(", ")}${last ? ` and ${inside(last)}` : ""} run today.`;
}
