import type { Metadata } from "next";

import { MyPhones } from "@/app/customer/phones/my-phones";
import { Page } from "@/components/layout/frame";
import { signedIn } from "@/lib/signed-in";

export const metadata: Metadata = { title: "My phones" };

/** /phones: phones in the browser, with my own apps. */
export default async function PhonesPage() {
  await signedIn("/phones");
  return (
    <Page title="My phones" lead="Phones in your browser, with your own apps. A phone stays until you delete it." choice>
      <MyPhones />
    </Page>
  );
}
