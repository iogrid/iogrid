import type { Metadata } from "next";

import { WorkloadsPanel } from "@/app/customer/workloads/panel";
import { Page } from "@/components/layout/frame";
import { signedIn } from "@/lib/signed-in";

export const metadata: Metadata = { title: "Open an address through a home" };

export default async function AddressesPage() {
  await signedIn("/builds/addresses");
  return (
    <Page
      title="Open an address through a home"
      lead="For developers: open an address through a home connection, and see what became of it."
      back={{ href: "/builds", word: "Keys for your tools" }}
      choice
    >
      <WorkloadsPanel />
    </Page>
  );
}
