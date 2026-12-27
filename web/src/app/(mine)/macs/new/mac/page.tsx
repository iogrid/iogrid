import type { Metadata } from "next";

import { WhichMac } from "@/components/macs/new";
import { programHasSwitches } from "@/lib/hosts";

export const metadata: Metadata = { title: "Connect a Mac" };

/** /macs/new/mac: which Mac it is, before anything is downloaded. */
export default function NewMacPage() {
  return <WhichMac switches={programHasSwitches()} />;
}
