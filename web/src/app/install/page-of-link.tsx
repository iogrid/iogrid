import type { Metadata } from "next";

import { VisitorPage } from "@/components/visitor-page";
import { buildUrl, installAppUrl } from "@/lib/hosts";
import { HEADS, type At } from "@/lib/install/words";

import { InstallLink } from "./link";

/**
 * What a messenger shows of the link, the same for everybody: who fetches a preview is not told
 * whose app it is, nor for which phone. There is no canonical address and no og:url: a program could take that one for
 * the link, and the part behind the # would be gone.
 */
export function previewOf(at: At): Metadata {
  const { title } = HEADS[at];
  const description = "Open this link on your phone.";
  return {
    title: { absolute: title },
    description,
    robots: { index: false, follow: false },
    referrer: "no-referrer",
    openGraph: { type: "website", siteName: "iogrid", title, description },
    twitter: { card: "summary", title, description },
  };
}

export function PageOfLink({ at }: { at: At }) {
  return (
    <VisitorPage>
      <InstallLink at={at} buildUrl={buildUrl()} appUrl={installAppUrl()} />
    </VisitorPage>
  );
}
