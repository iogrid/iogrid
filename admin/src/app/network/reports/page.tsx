import { Shell } from "@/components/layout/shell";
import { Reports } from "@/components/network/reports";

export const metadata = { title: "Reports" };

/** Tables for whoever looks at ioGrid from outside. */
export default function ReportsPage() {
  return (
    <Shell here="network">
      <Reports />
    </Shell>
  );
}
