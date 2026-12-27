import { notFound } from "next/navigation";

import { Shell } from "@/components/layout/shell";
import { OneMac } from "@/components/macs/mac";
import { isUuid } from "@/lib/ids";

export const metadata = { title: "A Mac" };

/** One machine, by its number: its name stands on the page only. */
export default async function MacPage({ params }: { params: Promise<{ id: string }> }) {
  const id = (await params).id.toLowerCase();
  if (!isUuid(id)) notFound();
  return (
    <Shell here="people">
      <OneMac key={id} id={id} />
    </Shell>
  );
}
