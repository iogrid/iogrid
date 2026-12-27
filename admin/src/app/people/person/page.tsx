import { redirect } from "next/navigation";

import { Shell } from "@/components/layout/shell";
import { Person } from "@/components/people/person";
import { isUuid } from "@/lib/ids";

export const metadata = { title: "A person" };

/** A person (`u`), a balance (`b`), or both. Their numbers stand in the address of the page, and never a name or a mail address. */
export default async function PersonPage({ searchParams }: { searchParams: Promise<{ u?: string | string[]; b?: string | string[] }> }) {
  const { u, b } = await searchParams;
  const [user, balance] = [u, b].map((id) => (typeof id === "string" && isUuid(id.toLowerCase()) ? id.toLowerCase() : undefined));
  if (!user && !balance) redirect("/people");
  return (
    <Shell here="people">
      <Person user={user} balance={balance} />
    </Shell>
  );
}
