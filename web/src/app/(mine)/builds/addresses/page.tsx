import type { Metadata } from "next";
import { redirect } from "next/navigation";

import { WorkloadsPanel } from "@/app/customer/workloads/panel";
import { Page } from "@/components/layout/frame";
import { ADDRESSES_OPEN, PRODUCTS } from "@/content/products";
import { signedIn } from "@/lib/signed-in";

export const metadata: Metadata = { title: "Open an address through a home" };

export default async function AddressesPage() {
  if (!ADDRESSES_OPEN) redirect(PRODUCTS.proxy.page);
  await signedIn("/builds/addresses");
  return (
    <Page
      title="Open an address through a home"
      lead="See a website as a home sees it, and what became of each request."
      back={{ href: "/builds", word: "Builds and keys" }}
      choice
    >
      <WorkloadsPanel />
    </Page>
  );
}
