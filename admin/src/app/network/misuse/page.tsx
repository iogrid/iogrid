import { Shell } from "@/components/layout/shell";
import { AllMisuse } from "@/components/network/all-misuse";

export const metadata = { title: "Reports of misuse" };

/** What people have told us about a misuse, from the arrival to the decision. */
export default function MisusePage() {
  return (
    <Shell here="network">
      <AllMisuse />
    </Shell>
  );
}
