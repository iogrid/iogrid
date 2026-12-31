import { Shell } from "@/components/layout/shell";
import { AllRequests } from "@/components/people/their-data";

export const metadata = { title: "Requests about personal data" };

/** Who wants to see what we keep about them, or that we erase it, from the arrival to the end. */
export default function RequestsPage() {
  return (
    <Shell here="people">
      <AllRequests />
    </Shell>
  );
}
