import type { Metadata } from "next";
import { notFound } from "next/navigation";

import { OneProgram } from "@/components/programs/one-program";
import { type Query, signedIn, withQuery } from "@/lib/signed-in";

export const metadata: Metadata = { title: "My program" };

/** /programs/<id>: what it does now, its address, what it writes and what it costs. */
export default async function OneProgramPage({ params, searchParams }: { params: Promise<{ id: string }>; searchParams: Promise<Query> }) {
  const { id } = await params;
  if (!/^[0-9a-f]{32}$/.test(id)) notFound();
  await signedIn(withQuery(`/programs/${id}`, await searchParams));
  return <OneProgram id={id} />;
}
