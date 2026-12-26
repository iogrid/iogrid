import type { Metadata } from "next";
import { notFound } from "next/navigation";

import { OnePhone } from "@/components/phones/one-phone";
import { signedIn } from "@/lib/signed-in";

export const metadata: Metadata = { title: "About a phone" };

/** /phones/<id>: about one phone. The phone itself is /phone/<id>. */
export default async function OnePhonePage({ params, searchParams }: { params: Promise<{ id: string }>; searchParams: Promise<{ bring?: string | string[] }> }) {
  const { id } = await params;
  if (!/^[0-9a-f]{32}$/.test(id)) notFound();
  await signedIn(`/phones/${id}`);
  return <OnePhone id={id} bring={(await searchParams).bring === "1"} />;
}
