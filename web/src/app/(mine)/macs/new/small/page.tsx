import type { Metadata } from "next";

import { SmallMac } from "@/components/macs/new";
import { auth } from "@/lib/auth";
import { isClosed } from "@/lib/closed";
import { programHasSwitches } from "@/lib/hosts";

export const metadata: Metadata = { title: "A small Mac" };

/** /macs/new/small: a Mac that is too small for iPhones and builds runs Android phones, and earns. */
export default async function SmallMacPage() {
  return <SmallMac signedIn={!!(await auth())?.user} closed={isClosed()} switches={programHasSwitches()} />;
}
