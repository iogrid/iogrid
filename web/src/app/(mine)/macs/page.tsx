import type { Metadata } from "next";

import { Macs } from "@/components/macs/macs";
import { programHasSwitches } from "@/lib/hosts";
import { signedIn } from "@/lib/signed-in";

export const metadata: Metadata = { title: "My computers" };

/** /macs: my Mac, or all of them: what each does now, what it earned, and what its owner can do with it. */
export default async function MacsPage() {
  await signedIn("/macs");
  return <Macs switches={programHasSwitches()} />;
}
