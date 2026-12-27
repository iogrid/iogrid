import type { Metadata } from "next";

import { WhichMac } from "@/components/macs/new";
import { programHasSwitches } from "@/lib/hosts";

export const metadata: Metadata = { title: "Connect a Mac" };

/** /macs/new: which Mac it is, before anything is downloaded. Everybody may read this and the next two. */
export default function NewMacPage() {
  return <WhichMac switches={programHasSwitches()} />;
}
