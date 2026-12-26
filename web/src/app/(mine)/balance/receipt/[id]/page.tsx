import type { Metadata } from "next";
import { notFound } from "next/navigation";

import { ReceiptPage } from "@/components/balance/receipt";
import { signedIn } from "@/lib/signed-in";

export const metadata: Metadata = { title: "Receipt" };

/** /balance/receipt/<id>: what was bought, what it cost and when. One that can be printed or saved. */
export default async function OneReceipt({ params }: { params: Promise<{ id: string }> }) {
  const { id } = await params;
  if (!/^[0-9a-f-]{36}$/i.test(id)) notFound();
  await signedIn(`/balance/receipt/${id}`);
  return <ReceiptPage id={id} />;
}
