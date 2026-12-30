import { notFound } from "next/navigation";

import { Shell } from "@/components/layout/shell";
import { OneCustomer } from "@/components/network/one";
import { isUuid } from "@/lib/ids";

export const metadata = { title: "A customer" };

/** One customer, by a number: the address stands on the page only. */
export default async function CustomerPage({ params }: { params: Promise<{ id: string }> }) {
  const id = (await params).id.toLowerCase();
  if (!isUuid(id)) notFound();
  return (
    <Shell here="network">
      <OneCustomer key={id} id={id} />
    </Shell>
  );
}
