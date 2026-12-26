import type { Metadata } from "next";

import { NewPhone } from "@/components/phones/new-phone";
import { type Query, signedIn, withQuery } from "@/lib/signed-in";

export const metadata: Metadata = { title: "A new phone" };

/** /phones/new: which phone, which app, and it opens. */
export default async function NewPhonePage({ searchParams }: { searchParams: Promise<Query> }) {
  const query = await searchParams;
  await signedIn(withQuery("/phones/new", query));
  const { build, file } = query;
  const one = (value?: string | string[]) => (typeof value === "string" ? value : undefined);
  return <NewPhone from={{ build_id: one(build), artifact: one(file) }} />;
}
