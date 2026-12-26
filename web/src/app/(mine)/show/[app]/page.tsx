import type { Metadata } from "next";
import { notFound } from "next/navigation";

import { ShowApp } from "@/components/phones/show";
import { signedIn } from "@/lib/signed-in";

export const metadata: Metadata = { title: "Show an app to others" };

/** /show/<build>?file=<its result>: the link to this app. The address of the link itself is never in the one of this page. */
export default async function ShowAppPage({ params, searchParams }: { params: Promise<{ app: string }>; searchParams: Promise<{ file?: string | string[] }> }) {
  const { app } = await params;
  if (!/^[0-9a-f-]{8,36}$/.test(app)) notFound();
  const { file } = await searchParams;
  const artifact = typeof file === "string" ? file : undefined;
  await signedIn(`/show/${app}${artifact ? `?${new URLSearchParams({ file: artifact })}` : ""}`);
  return <ShowApp app={{ build_id: app, artifact }} />;
}
