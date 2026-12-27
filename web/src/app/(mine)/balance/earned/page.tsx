import type { Metadata } from "next";

import { Earned } from "@/components/balance/earned";
import { Place } from "@/components/phones/place";
import { Head } from "@/design";
import { signedIn } from "@/lib/signed-in";

export const metadata: Metadata = { title: "What my computers earned" };

export default async function EarnedPage() {
  await signedIn("/balance/earned");
  return (
    <Place>
      <Head title="What my computers earned" lead="Your share of each build and of each phone in the browser." back={{ href: "/balance", word: "My balance" }} />
      <Earned />
    </Place>
  );
}
