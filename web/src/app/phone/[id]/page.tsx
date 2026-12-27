import type { Metadata, Viewport } from "next";
import { notFound } from "next/navigation";

import { buildUrl } from "@/lib/hosts";
import { signedIn } from "@/lib/signed-in";

import { ItsWorkspace } from "./its-workspace";
import { OwnPhone } from "./own-phone";

export const metadata: Metadata = {
  title: "Your phone",
  robots: { index: false, follow: false },
  referrer: "no-referrer",
  appleWebApp: { capable: true, title: "My phone", statusBarStyle: "black-translucent" },
  other: { "apple-mobile-web-app-capable": "yes" },
};

/** As for a demo: also behind the notch and the bar at the bottom. */
export const viewport: Viewport = { width: "device-width", initialScale: 1, viewportFit: "cover" };

interface Props {
  params: Promise<{ id: string }>;
  searchParams: Promise<Record<string, string | string[] | undefined>>;
}

/**
 * /phone/<id>?workspace=<id>: one phone of a customer (ADR 0008), for whoever is signed in
 * (src/middleware.ts, and here for a session that has ended). It is outside of /customer, whose frame has no place around a phone.
 */
export default async function PhonePage({ params, searchParams }: Props) {
  const [{ id }, query] = await Promise.all([params, searchParams]);
  if (!/^[0-9a-f]{32}$/.test(id)) notFound();
  const workspace = typeof query.workspace === "string" ? query.workspace : "";
  await signedIn(`/phone/${id}${workspace && `?${new URLSearchParams({ workspace })}`}`);
  return (
    // Nothing of a website stands around it: it is the phone, or one thing that he has to know.
    <main id="page" className="io own1">
      {workspace ? <OwnPhone buildUrl={buildUrl()} id={id} workspace={workspace} /> : <ItsWorkspace buildUrl={buildUrl()} id={id} />}
    </main>
  );
}
