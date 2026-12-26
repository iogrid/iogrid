import type { Metadata } from "next";

import { Builds } from "@/components/builds/builds";
import { signedIn } from "@/lib/signed-in";

export const metadata: Metadata = { title: "Builds and keys" };

/** /builds: what the tools have ordered, and the keys that programs are signed in with. */
export default async function BuildsPage() {
  await signedIn("/builds");
  return <Builds />;
}
