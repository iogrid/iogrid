import type { Metadata } from "next";

import { Programs } from "@/components/programs/programs";
import { type Query, signedIn, withQuery } from "@/lib/signed-in";

export const metadata: Metadata = { title: "Computers" };

/** /programs: what of mine runs on other people's computers. */
export default async function ProgramsPage({ searchParams }: { searchParams: Promise<Query> }) {
  await signedIn(withQuery("/programs", await searchParams));
  return <Programs />;
}
