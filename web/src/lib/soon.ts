import { SOON, type SoonKey } from "@/content/products";
import { windowsVpnDownloadUrl } from "@/lib/hosts";

/** What is not open yet, in one sentence. Once there is an address for the package, Windows is no longer among it. */
export const whatComes = (key: SoonKey): string =>
  key === "vpn" && windowsVpnDownloadUrl() ? "Go online from another country on Android too." : SOON[key].what;
