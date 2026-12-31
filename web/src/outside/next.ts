import type { Service } from "@/lib/services";
import { PHONE_PAGE, SHOWN } from "@/outside/shown";

/** One step for each service: what runs is shown, and for what is coming one leaves an address. */
export const next = (s: Service): [word: string, href: string] =>
  s.key === "vpn" ? ["See the VPN", s.page] : s.key === "phones" ? ["See one open", `${PHONE_PAGE}#${SHOWN}`] : s.runs ? ["What it costs", "/prices"] : ["Tell me when", s.page];
