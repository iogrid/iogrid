import type { Metadata } from "next";

import { Earned } from "@/components/balance/earned";
import { Page } from "@/components/layout/frame";
import { signedIn } from "@/lib/signed-in";

export const metadata: Metadata = { title: "What my Macs earned" };

export default async function EarnedPage() {
  await signedIn("/balance/earned");
  return (
    <Page title="What my Macs earned" lead="Your share of each build and of each phone in the browser." back={{ href: "/balance", word: "My balance" }}>
      <Earned />
    </Page>
  );
}
