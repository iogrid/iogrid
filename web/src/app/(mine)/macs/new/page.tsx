import type { Metadata } from "next";

import { WhichMac } from "@/components/macs/new";
import { programHasSwitches } from "@/lib/hosts";

export const metadata: Metadata = { title: "Share a computer" };

/** /macs/new: which computer it is, before anything is downloaded. Everybody may read this and the next three. */
export default function NewMacPage() {
  return <WhichMac switches={programHasSwitches()} />;
}
