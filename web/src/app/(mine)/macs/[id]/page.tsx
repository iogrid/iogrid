import type { Metadata } from "next";

import { Macs } from "@/components/macs/macs";
import { ownerTermsVersion } from "@/content/owner-terms";
import { homesArePlaces, programHasSwitches } from "@/lib/hosts";
import { signedIn } from "@/lib/signed-in";

export const metadata: Metadata = { title: "My computer" };

/** /macs/<id>: one Mac of several. */
export default async function MacPage({ params }: { params: Promise<{ id: string }> }) {
  const { id } = await params;
  await signedIn(`/macs/${encodeURIComponent(id)}`);
  const switches = programHasSwitches();
  return <Macs id={id} switches={switches} version={ownerTermsVersion(switches, homesArePlaces())} />;
}
