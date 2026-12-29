import type { Metadata } from "next";

import { Place } from "@/components/phones/place";
import { TeamPage } from "@/components/you/team";
import { type Query, signedIn, withQuery } from "@/lib/signed-in";

export const metadata: Metadata = { title: "My team" };

/** /you/team: who uses one balance with me. */
export default async function Team({ searchParams }: { searchParams: Promise<Query> }) {
  await signedIn(withQuery("/you/team", await searchParams));
  return (
    <Place>
      <TeamPage />
    </Place>
  );
}
