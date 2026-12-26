import type { Metadata } from "next";

import { ShowApp } from "@/components/phones/show";
import { type Query, signedIn, withQuery } from "@/lib/signed-in";

export const metadata: Metadata = { title: "Show an app to others" };

/** /show: which app, and then the link to it. */
export default async function ShowPage({ searchParams }: { searchParams: Promise<Query> }) {
  await signedIn(withQuery("/show", await searchParams));
  return <ShowApp />;
}
