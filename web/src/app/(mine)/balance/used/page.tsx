import type { Metadata } from "next";

import { UsageView } from "@/app/customer/usage/view";
import { Page } from "@/components/layout/frame";
import { signedIn } from "@/lib/signed-in";

export const metadata: Metadata = { title: "What I used" };

export default async function UsedPage() {
  await signedIn("/balance/used");
  return (
    <Page title="What I used" lead="The last 30 days, day by day." back={{ href: "/balance", word: "My balance" }} choice>
      <UsageView />
    </Page>
  );
}
