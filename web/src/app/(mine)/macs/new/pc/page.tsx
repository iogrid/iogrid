import type { Metadata } from "next";

import { Pc } from "@/components/macs/new";
import { auth } from "@/lib/auth";
import { isClosed } from "@/lib/closed";
import { programHasSwitches } from "@/lib/hosts";
import type { Query } from "@/lib/signed-in";

export const metadata: Metadata = { title: "A Windows or Linux computer" };

/** /macs/new/pc: what a computer that is no Mac will do, and the way to connect it. `?on=windows` or `linux`. */
export default async function PcPage({ searchParams }: { searchParams: Promise<Query> }) {
  const { on } = await searchParams;
  return <Pc on={on === "linux" ? "linux" : "windows"} signedIn={!!(await auth())?.user} closed={isClosed()} switches={programHasSwitches()} />;
}
