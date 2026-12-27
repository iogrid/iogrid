import { Shell } from "@/components/layout/shell";
import { Today } from "@/components/today/today";

export const metadata = { title: { absolute: "Today, ioGrid inside" } };

/**
 * Today: what needs a person now. Who may open it is decided before it, for every page of this app
 * (src/middleware.ts), and once more behind it, for every call (src/lib/bff-proxy.ts and gateway-bff).
 */
export default function TodayPage() {
  return (
    <Shell here="today">
      <Today />
    </Shell>
  );
}
