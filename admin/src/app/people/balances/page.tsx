import { Shell } from "@/components/layout/shell";
import { AllBalances } from "@/components/money/all-balances";
import { Head } from "@/design";

export const metadata = { title: "Balances" };

/** What the balances have and hold, by the numbers of the ledger. */
export default function BalancesPage() {
  return (
    <Shell here="people">
      <Head title="Balances" lead="What people pay their builds and phones from. What waits for a decision stands on Today." back={{ href: "/people", word: "People" }} />
      <div className="sec end">
        <AllBalances />
      </div>
    </Shell>
  );
}
