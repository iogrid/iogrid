import type { Metadata } from "next";

import { NewPhone } from "@/components/phones/new-phone";
import { signedIn } from "@/lib/signed-in";

export const metadata: Metadata = { title: "A new phone" };

/** /phones/new: which phone, which app, and it opens. */
export default async function NewPhonePage({ searchParams }: { searchParams: Promise<Record<string, string | string[] | undefined>> }) {
  await signedIn("/phones/new");
  const { build, file } = await searchParams;
  const one = (value?: string | string[]) => (typeof value === "string" ? value : undefined);
  return <NewPhone from={{ build_id: one(build), artifact: one(file) }} />;
}
