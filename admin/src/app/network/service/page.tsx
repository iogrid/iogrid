import { Shell } from "@/components/layout/shell";
import { Service } from "@/components/network/service";

export const metadata = { title: "How the service does" };

/** What worked and how long it took, lately. */
export default function ServicePage() {
  return (
    <Shell here="network">
      <Service />
    </Shell>
  );
}
