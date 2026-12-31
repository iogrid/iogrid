import { notFound } from "next/navigation";

import { Shell } from "@/components/layout/shell";
import { OneComputer } from "@/components/network/one";
import { isUuid } from "@/lib/ids";

export const metadata = { title: "A computer" };

/** One computer, by its number: its name stands on the page only. */
export default async function ComputerPage({ params }: { params: Promise<{ id: string }> }) {
  const id = (await params).id.toLowerCase();
  if (!isUuid(id)) notFound();
  return (
    <Shell here="network">
      <OneComputer key={id} id={id} />
    </Shell>
  );
}
