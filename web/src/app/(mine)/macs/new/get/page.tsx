import type { Metadata } from "next";
import { headers } from "next/headers";

import { GetIoGrid } from "@/components/macs/get";
import { GoOnAtTheMac } from "@/components/macs/new";
import { apiUrl, macDownloadUrl, programHasSwitches, siteUrl } from "@/lib/hosts";
import { detectSystem, SYSTEMS } from "@/lib/pairing";
import { signedIn } from "@/lib/signed-in";

export const metadata: Metadata = { title: "Connect this Mac" };

type Asked = { system?: string | string[]; here?: string | string[] };

/**
 * /macs/new/get, and /mac for whoever types it: the program for the computer at which somebody sits. On a
 * phone it says where to go on, for the program has to be on the Mac. `?system=win` chooses another system,
 * and `?here` shows the line on a phone all the same.
 */
export default async function GetPage({ searchParams }: { searchParams: Promise<Asked> }) {
  const asked = await searchParams;
  const search = new URLSearchParams(Object.entries(asked).flatMap(([name, value]) => (typeof value === "string" ? [[name, value]] : []))).toString();
  const { email } = await signedIn(`/macs/new/get${search ? `?${search}` : ""}`);
  const chosen = SYSTEMS.find((s) => s.id === asked.system)?.id;
  const system = chosen ?? detectSystem((await headers()).get("user-agent") ?? "");
  if (!system && asked.here === undefined) return <GoOnAtTheMac address={`${new URL(siteUrl()).host}/mac`} email={email ?? ""} />;
  return (
    <GetIoGrid
      initialSystem={system ?? "mac"}
      installation={{ site: siteUrl(), api: apiUrl() }}
      macDownload={macDownloadUrl()}
      switches={programHasSwitches()}
    />
  );
}
