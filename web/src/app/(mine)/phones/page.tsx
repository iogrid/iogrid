import type { Metadata } from "next";

import { MyPhones } from "@/components/phones/my-phones";
import { signedIn } from "@/lib/signed-in";

export const metadata: Metadata = { title: "My phones" };

/** /phones: all my phones, what they do, and the way into each. */
export default async function PhonesPage() {
  await signedIn("/phones");
  return <MyPhones />;
}
