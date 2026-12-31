import type { Metadata } from "next";
import { notFound } from "next/navigation";

import { OneBuild } from "@/components/builds/one-build";
import { type Query, signedIn, withQuery } from "@/lib/signed-in";

export const metadata: Metadata = { title: "My build" };

/** /builds/<id>: what became of it, the film and the pictures of its tests, and its way to TestFlight. */
export default async function OneBuildPage({ params, searchParams }: { params: Promise<{ id: string }>; searchParams: Promise<Query> }) {
  const { id } = await params;
  if (!/^[0-9a-f]{32}$/.test(id)) notFound();
  await signedIn(withQuery(`/builds/${id}`, await searchParams));
  return <OneBuild id={id} />;
}
