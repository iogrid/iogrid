import type { Metadata } from "next";
import { NotAvailableYet } from "@/components/marketing/not-available-yet";
import { PRODUCTS } from "@/content/products";

export const metadata: Metadata = {
  title: "Containers — not available yet",
  description:
    "Running customers' containers on home PCs and Macs is planned and cannot be ordered yet.",
};

export default function ComputePage() {
  return (
    <NotAvailableYet
      product={PRODUCTS.containers}
      title="Your containers on home PCs and Macs."
      plan="You name a container image and the limits for cores, memory and time. iogrid runs it on the idle machine of somebody who chose this kind of work, and sends you the output."
      missing={[
        "The provider program does not run containers yet. It refuses every such job.",
        "A container has to be kept apart from the owner's own files and network. How we do that is not decided yet.",
        "The limits that the owner sets have to hold on a real machine, and a test has to prove it.",
      ]}
    />
  );
}
