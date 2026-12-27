import type { Metadata } from "next";
import { headers } from "next/headers";

import { WhichComputer } from "@/components/macs/new";
import { detectSystem } from "@/lib/pairing";

export const metadata: Metadata = { title: "Add a computer" };

/** /macs/new: which computer it is. Everybody may read this and the next three. */
export default async function NewComputerPage() {
  return <WhichComputer here={detectSystem((await headers()).get("user-agent") ?? "")} />;
}
