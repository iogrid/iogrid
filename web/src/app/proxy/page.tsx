import type { Metadata } from "next";
import { NotAvailableYet } from "@/components/marketing/not-available-yet";
import { PRODUCTS } from "@/content/products";

export const metadata: Metadata = {
  title: "Residential proxy — not open yet",
  description: PRODUCTS.proxy.summary,
};

export default function ProxyPage() {
  return (
    <NotAvailableYet
      product={PRODUCTS.proxy}
      title="Requests through the connections of real homes."
      plan="Your program sends its requests through ioGrid, and they reach a website from the internet connection of somebody who shares it. That person sees which website it was and for which customer, and can stop at any time. The program for it is written and switched off. We will name a price when it opens."
      missing={[
        "What passes through is counted for your bill. A store of its own for these counts comes first, so that none is lost.",
        "The people who share their connection choose which kinds of requests they pass on. The website saves this choice, and the machines do not receive it yet.",
      ]}
    />
  );
}
