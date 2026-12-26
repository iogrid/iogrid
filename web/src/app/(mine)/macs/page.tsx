import type { Metadata } from "next";

import { ProvideOverview } from "@/app/provider/overview";
import { Page } from "@/components/layout/frame";
import { ButtonLink } from "@/design";
import { programHasSwitches } from "@/lib/hosts";
import { signedIn } from "@/lib/signed-in";

export const metadata: Metadata = { title: "My Macs" };

/** /macs: what each of my machines does, what it earns, and what it may do. */
export default async function MacsPage() {
  await signedIn("/macs");
  return (
    <Page
      title="My Macs"
      lead="What they earn, and whether they take work."
      actions={
        <div className="row" style={{ marginTop: 20 }}>
          <ButtonLink small href="/macs/new">
            Connect a Mac
          </ButtonLink>
          <ButtonLink look="word" href="/macs/reports">
            What they report
          </ButtonLink>
        </div>
      }
    >
      <ProvideOverview switches={programHasSwitches()} />
    </Page>
  );
}
