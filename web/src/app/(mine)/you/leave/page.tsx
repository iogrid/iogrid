import type { Metadata } from "next";

import { Place } from "@/components/phones/place";
import { LeavePage } from "@/components/you/leave";
import { signedIn } from "@/lib/signed-in";

export const metadata: Metadata = { title: "Delete my account" };

/** /you/leave: the account goes in seven days, or stays. */
export default async function Leave() {
  await signedIn("/you/leave");
  return (
    <Place>
      <LeavePage />
    </Place>
  );
}
