import { notFound } from "next/navigation";

import { Shell } from "@/components/layout/shell";
import { OneMisuse } from "@/components/network/one-misuse";
import { isUuid } from "@/lib/ids";

export const metadata = { title: "A report of misuse" };

/** One report, by its number: who told us stands on the page only. */
export default async function OneMisusePage({ params }: { params: Promise<{ id: string }> }) {
  const id = (await params).id.toLowerCase();
  if (!isUuid(id)) notFound();
  return (
    <Shell here="network">
      <OneMisuse key={id} id={id} />
    </Shell>
  );
}
