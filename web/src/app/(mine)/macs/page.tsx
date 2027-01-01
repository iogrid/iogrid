import type { Metadata } from "next";

import { Macs } from "@/components/macs/macs";
import { ownerTermsVersion } from "@/content/owner-terms";
import { homesArePlaces, programHasSwitches } from "@/lib/hosts";
import { signedIn } from "@/lib/signed-in";

export const metadata: Metadata = { title: "My computers" };

/** /macs: my Mac, or all of them: what each does now, what it earned, and what its owner can do with it. */
export default async function MacsPage() {
  await signedIn("/macs");
  const switches = programHasSwitches();
  return <Macs switches={switches} version={ownerTermsVersion(switches, homesArePlaces())} />;
}
