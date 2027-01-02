import { siteUrl } from "@/lib/hosts";
import { landing, START } from "@/lib/landing";

/** The way in. `to` is the page that somebody wanted when he had to sign in first. */
export const door = (to?: string, error?: string) =>
  to || error ? `/in?${new URLSearchParams({ ...(to && { to }), ...(error && { error }) })}` : "/in";

/** Where somebody without an invitation asks for one, and what brings him. */
export const ask = (wants?: Wants) => (wants ? `/ask?${new URLSearchParams({ for: wants })}` : "/ask");
export type Wants = "phone" | "mac" | "vpn";
export const isWants = (v: unknown): v is Wants => v === "phone" || v === "mac" || v === "vpn";

/** What somebody wants from the outside: his phones, a Mac that he connects (open to everybody), his Macs, his balance. */
export const MY = { phones: "/phones", newMac: "/macs/new", macs: "/macs", balance: "/balance" } as const;

/** The page of this website that a return address names, compared by its origin. Undefined: it names none. */
export function ownPage(to: string | string[] | undefined): string | undefined {
  if (typeof to !== "string" || !to || !URL.canParse(to, siteUrl())) return undefined;
  const { origin, pathname, search, hash } = new URL(to, siteUrl());
  // "//x" at the beginning would be another website for the browser.
  return origin === siteUrl() && !pathname.startsWith("//") ? pathname + search + hash : undefined;
}

/**
 * Where the door leads on to: a page of this website, whatever stands in the address, and else
 * into ioGrid. Never back to the door.
 */
export function wanted(to: string | string[] | undefined): string {
  const page = ownPage(to);
  return page && !/^\/(?:in|ask|account)\/?(?:[?#]|$)/.test(page) ? landing(page) : START;
}

/** One sentence on what comes after the door. */
export function after(to: string): string {
  const under = (...pages: string[]) => pages.some((p) => to === p || to.startsWith(`${p}/`) || to.startsWith(`${p}?`));
  if (under("/phones", "/phone")) return "Then you are at your phones.";
  if (under("/programs")) return "Then you are at your programs.";
  if (under("/show")) return "Then you show your app to others.";
  if (under("/use/vpn")) return "Then your iPhone gets its way through your own home.";
  if (under("/balance/vpn")) return "Then you get your month of the VPN.";
  if (under("/balance")) return "Then you see your balance.";
  if (under("/connect/app")) return "Then you see what the program asks for.";
  if (under("/connect")) return "Then we connect your computer.";
  if (under("/macs/new/get")) return `Then you get ioGrid for your ${/[?&]system=mac\b/.test(to) ? "Mac" : "computer"}.`;
  if (under("/macs")) return "Then you are at your computers.";
  return "";
}
