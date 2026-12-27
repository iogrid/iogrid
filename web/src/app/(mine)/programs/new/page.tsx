import type { Metadata } from "next";

import { NewProgram } from "@/components/programs/new-program";
import { type Query, signedIn, withQuery } from "@/lib/signed-in";

export const metadata: Metadata = { title: "Start a program" };

/** /programs/new: which image, how big, how safe, and it starts. */
export default async function NewProgramPage({ searchParams }: { searchParams: Promise<Query> }) {
  await signedIn(withQuery("/programs/new", await searchParams));
  return <NewProgram />;
}
