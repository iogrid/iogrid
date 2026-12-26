import type { Metadata } from "next";

import { NewPhone } from "@/components/phones/new-phone";
import { signedIn } from "@/lib/signed-in";

export const metadata: Metadata = { title: "A new phone" };

/** /phones/new: which phone, which app, and it opens. */
export default async function NewPhonePage() {
  await signedIn("/phones/new");
  return <NewPhone />;
}
