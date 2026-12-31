import { Shell } from "@/components/layout/shell";
import { Network } from "@/components/network/network";

export const metadata = { title: "Network" };

/** The network: who provides, who uses it, and what goes through. */
export default function NetworkPage() {
  return (
    <Shell here="network">
      <Network />
    </Shell>
  );
}
