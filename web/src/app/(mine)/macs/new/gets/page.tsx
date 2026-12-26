import type { Metadata } from "next";

import { WhatItBrings } from "@/components/macs/new";
import { auth } from "@/lib/auth";
import { isClosed } from "@/lib/closed";
import { programHasSwitches } from "@/lib/hosts";

export const metadata: Metadata = { title: "What a Mac would bring" };

/** /macs/new/gets: what a Mac with enough memory would bring, by the price list. */
export default async function WhatItBringsPage() {
  return <WhatItBrings signedIn={!!(await auth())?.user} closed={isClosed()} switches={programHasSwitches()} />;
}
