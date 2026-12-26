import { Shell } from "@/components/layout/shell";
import { Head } from "@/design";
import { CreditPanel } from "./panel";

export const metadata = { title: "Credit" };

/** /credit — what the workspaces have to pay their iOS builds from. */
export default function AdminCreditPage() {
  return (
    <Shell here="people">
      <Head
        title="Credit"
        lead="A workspace pays each started minute of its iOS builds from this balance."
        back={{ href: "/people", word: "People" }}
      />
      <div className="sec end">
        <CreditPanel />
      </div>
    </Shell>
  );
}
