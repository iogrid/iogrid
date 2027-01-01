import { SOON, SOON_KEYS, type SoonKey } from "@/content/products";
import { androidVpnDownloadUrl, macVpnDownloadUrl, windowsVpnDownloadUrl } from "@/lib/hosts";
import { all } from "@/lib/vpn";

/** What is not open yet, in one sentence, or "". The VPN is there for a device once there is an address for its package. */
export function whatComes(key: SoonKey): string {
  if (key !== "vpn") return SOON[key].what;
  const missing = all([!macVpnDownloadUrl() && "the Mac", !windowsVpnDownloadUrl() && "Windows", !androidVpnDownloadUrl() && "Android"]);
  return missing && `Go online from another country on ${missing} too.`;
}

export const notOpenYet = () => SOON_KEYS.filter((key) => whatComes(key));
