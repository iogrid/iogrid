import type { Metadata } from "next";
import { headers } from "next/headers";

import { GetIoGrid } from "@/components/macs/get";
import { GoOnThere } from "@/components/macs/new";
import { apiUrl, macDownloadUrl, programHasSwitches, siteUrl } from "@/lib/hosts";
import { detectSystem, SYSTEMS } from "@/lib/pairing";
import { signedIn } from "@/lib/signed-in";

export const metadata: Metadata = { title: "Connect a computer" };

type Asked = { system?: string | string[]; here?: string | string[] };

/**
 * /macs/new/get, and /mac or /pc for whoever types it: the program for the computer at which somebody sits. On a
 * phone it says where to go on, for the program has to be on the computer. `?system=win` chooses another
 * system, and `?here` shows the line on a phone all the same.
 */
export default async function GetPage({ searchParams }: { searchParams: Promise<Asked> }) {
  const asked = await searchParams;
  const search = new URLSearchParams(Object.entries(asked).flatMap(([name, value]) => (typeof value === "string" ? [[name, value]] : []))).toString();
  const { email } = await signedIn(`/macs/new/get${search ? `?${search}` : ""}`);
  const chosen = SYSTEMS.find((s) => s.id === asked.system)?.id;
  const here = detectSystem((await headers()).get("user-agent") ?? "");
  if (!here && asked.here === undefined) {
    return <GoOnThere address={`${new URL(siteUrl()).host}/${!chosen || chosen === "mac" ? "mac" : "pc"}`} email={email ?? ""} system={chosen} />;
  }
  return (
    <GetIoGrid
      initialSystem={chosen ?? here ?? "mac"}
      installation={{ site: siteUrl(), api: apiUrl() }}
      macDownload={macDownloadUrl()}
      switches={programHasSwitches()}
    />
  );
}
