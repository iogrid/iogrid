import type { Metadata } from "next";
import { headers } from "next/headers";

import { AddMachine } from "@/app/onboard/add-machine";
import { Page } from "@/components/layout/frame";
import { apiUrl, macDownloadUrl, programHasSwitches, siteUrl } from "@/lib/hosts";
import { detectSystem } from "@/lib/pairing";
import { signedIn } from "@/lib/signed-in";

export const metadata: Metadata = { title: "Connect a Mac" };

/**
 * /macs/new: the installer for the system that somebody is on, and what each command does. The program
 * itself says how a machine is connected. Whoever already has a machine sees the same page: he adds one more.
 */
export default async function NewMacPage() {
  const { email } = await signedIn("/macs/new");
  const system = detectSystem((await headers()).get("user-agent") ?? "");
  return (
    <Page
      title="Connect a Mac"
      lead={`Put the ioGrid program on it, and connect it to ${email ?? "your account"}. Linux and Windows work too.`}
      back={{ href: "/macs", word: "My Macs" }}
    >
      <div className="max-w-2xl">
        <AddMachine initialSystem={system ?? "mac"} installation={{ site: siteUrl(), api: apiUrl() }} macDownload={macDownloadUrl()} switches={programHasSwitches()} />
      </div>
    </Page>
  );
}
