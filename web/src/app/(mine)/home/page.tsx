import type { Metadata } from "next";
import { headers } from "next/headers";

import { Home } from "@/components/home/home";
import { androidVpnDownloadUrl, apiUrl, macVpnDownloadUrl, windowsVpnDownloadUrl } from "@/lib/hosts";
import { signedIn } from "@/lib/signed-in";
import { deviceOf } from "@/lib/vpn";
import { tellMe } from "@/outside/actions";

export const metadata: Metadata = { title: "Home" };

/** /home: the one balance, what comes in, what goes out, and the five services. */
export default async function HomePage() {
  await signedIn("/home");
  const device = deviceOf((await headers()).get("user-agent") ?? "");
  const packages = { mac: macVpnDownloadUrl() !== "", windows: windowsVpnDownloadUrl() !== "", android: androidVpnDownloadUrl() !== "" };
  return <Home tellMe={tellMe} api={apiUrl()} device={device} packages={packages} />;
}
