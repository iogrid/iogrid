import type { Metadata } from "next";

import { AuditFeed } from "@/app/provider/audit/feed";
import { Page } from "@/components/layout/frame";
import { signedIn } from "@/lib/signed-in";

export const metadata: Metadata = { title: "What my computers report" };

export default async function ReportsPage() {
  await signedIn("/macs/reports");
  return (
    <Page
      title="What my computers report"
      lead="Suspicious requests of customers for internet traffic stand here too. Builds and phones are listed in your balance. You cannot block a customer, a category or a destination yet; to refuse all of them, stop the program on the machine."
      back={{ href: "/macs", word: "My computers" }}
    >
      <AuditFeed />
    </Page>
  );
}
